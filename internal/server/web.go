package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed web
var webFS embed.FS

const maxGenContent = 24000

// ---- static serving ----

var mimeTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".ico":  "image/x-icon",
	".json": "application/json",
}

func (s *Server) handleWeb(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpErr(w, http.StatusNotFound, "unknown endpoint: "+r.Method+" "+r.URL.Path)
		return
	}
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "web assets unavailable")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	data, err := fs.ReadFile(sub, path)
	if err != nil {
		// SPA fallback: unknown non-api path serves the app shell.
		data, err = fs.ReadFile(sub, "index.html")
		if err != nil {
			httpErr(w, http.StatusNotFound, "not found")
			return
		}
		path = "index.html"
	}
	ct := "application/octet-stream"
	if i := strings.LastIndex(path, "."); i >= 0 {
		if m, ok := mimeTypes[path[i:]]; ok {
			ct = m
		}
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

// ---- request helpers ----

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func (s *Server) genContent(setID, sourceID string) string {
	if set, ok := s.store.GetSet(setID); ok && set.VaultNote != "" {
		if sourceID == "vault-note" || sourceID == "" {
			if content, err := s.readTopic(set.VaultNote); err == nil {
				if sourceID == "vault-note" {
					return truncate(content, maxGenContent)
				}
				var b strings.Builder
				b.WriteString(truncate(content, maxGenContent/2))
				for _, src := range s.store.ListSources(setID) {
					b.WriteString("\n### " + src.Title + "\n")
					b.WriteString(truncate(src.Content, maxGenContent/4))
					if b.Len() >= maxGenContent {
						break
					}
				}
				return truncate(b.String(), maxGenContent)
			}
		}
	}
	if sourceID != "" {
		if src, ok := s.store.GetSource(sourceID); ok {
			return truncate(src.Title+"\n\n"+src.Content, maxGenContent)
		}
	}
	return truncate(s.store.CombinedText(setID), maxGenContent)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n…[truncated]"
}

// ---- study sets ----

func (s *Server) handleSetsList(w http.ResponseWriter, r *http.Request) {
	jsonResp(w, http.StatusOK, map[string]any{"sets": s.store.ListSets()})
}

func (s *Server) handleSetsCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpErr(w, http.StatusBadRequest, "name required")
		return
	}
	jsonResp(w, http.StatusCreated, s.store.CreateSet(strings.TrimSpace(req.Name)))
}

func (s *Server) handleSetsGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st, ok := s.store.GetSet(id)
	if !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	// Source content lives in separate files and may be very large. Send a short
	// preview rather than the entire document with every study-set page load.
	type sourcePreview struct {
		ID           string `json:"id"`
		Kind         string `json:"kind"`
		Title        string `json:"title"`
		Preview      string `json:"preview"`
		NextRune     int    `json:"next_rune"`
		ResourcePath string `json:"resource_path,omitempty"`
	}
	sources := make([]sourcePreview, 0)
	for _, src := range s.store.ListSources(id) {
		end := len(src.Content)
		count := 0
		for i := range src.Content {
			if count == 300 {
				end = i
				break
			}
			count++
		}
		sources = append(sources, sourcePreview{ID: src.ID, Kind: src.Kind, Title: src.Title, Preview: src.Content[:end], NextRune: src.NextRune, ResourcePath: src.ResourcePath})
	}
	response := map[string]any{
		"set":     st,
		"sources": sources,
		"notes":   s.store.ListNotes(id),
		"cards":   s.store.ListCards(id),
		"stats":   s.store.SetStats(id),
	}
	if st.VaultNote != "" {
		note, err := s.topicNote(st)
		if err != nil {
			httpErr(w, http.StatusNotFound, "vault note unavailable")
			return
		}
		response["vault_note"] = note
		resourceDir, files := s.resourceInfo(st)
		response["resource_dir"] = resourceDir
		response["resource_files"] = files
	}
	jsonResp(w, http.StatusOK, response)
}

func (s *Server) handleSetsUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpErr(w, http.StatusBadRequest, "name required")
		return
	}
	if !s.store.RenameSet(id, strings.TrimSpace(req.Name)) {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetsDelete(w http.ResponseWriter, r *http.Request) {
	s.store.DeleteSet(r.PathValue("id"))
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- sources ----

func (s *Server) handleSourceAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID   string `json:"set_id"`
		Kind    string `json:"kind"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if req.SetID == "" || strings.TrimSpace(req.Content) == "" {
		httpErr(w, http.StatusBadRequest, "set_id and content required")
		return
	}
	if _, ok := s.store.GetSet(req.SetID); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	if req.Kind == "" {
		req.Kind = "text"
	}
	if req.Title == "" {
		req.Title = "Untitled"
	}
	set, _ := s.store.GetSet(req.SetID)
	var resourcePath string
	if set.VaultNote != "" {
		var err error
		resourcePath, err = s.saveResource(set, req.Title+".md", []byte(req.Content))
		if err != nil {
			httpErr(w, http.StatusInternalServerError, "cannot save resource in vault: "+err.Error())
			return
		}
	}
	src := s.store.AddSource(req.SetID, req.Kind, req.Title, req.Content)
	if resourcePath != "" {
		s.store.LinkSourceResource(src.ID, resourcePath)
	}
	jsonResp(w, http.StatusCreated, src)
}

func (s *Server) handleSourceDelete(w http.ResponseWriter, r *http.Request) {
	s.store.DeleteSource(r.PathValue("id"))
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- notes ----

func (s *Server) handleNoteAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID string `json:"set_id"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := decodeJSON(r, &req); err != nil || req.SetID == "" {
		httpErr(w, http.StatusBadRequest, "set_id required")
		return
	}
	if _, ok := s.store.GetSet(req.SetID); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	if set, _ := s.store.GetSet(req.SetID); set.VaultNote != "" {
		httpErr(w, http.StatusConflict, "edit the linked Obsidian note instead")
		return
	}
	jsonResp(w, http.StatusCreated, s.store.AddNote(req.SetID, req.Title, req.Body))
}

func (s *Server) handleNoteUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !s.store.UpdateNote(id, req.Title, req.Body) {
		httpErr(w, http.StatusNotFound, "note not found")
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleNoteDelete(w http.ResponseWriter, r *http.Request) {
	s.store.DeleteNote(r.PathValue("id"))
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- cards ----

func (s *Server) handleCardAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID string   `json:"set_id"`
		Front string   `json:"front"`
		Back  string   `json:"back"`
		Tags  []string `json:"tags"`
	}
	if err := decodeJSON(r, &req); err != nil || req.SetID == "" {
		httpErr(w, http.StatusBadRequest, "set_id required")
		return
	}
	if strings.TrimSpace(req.Front) == "" {
		httpErr(w, http.StatusBadRequest, "front required")
		return
	}
	if _, ok := s.store.GetSet(req.SetID); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	jsonResp(w, http.StatusCreated, s.store.AddCard(req.SetID, req.Front, req.Back, req.Tags))
}

func (s *Server) handleCardUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Front string   `json:"front"`
		Back  string   `json:"back"`
		Tags  []string `json:"tags"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !s.store.UpdateCard(id, req.Front, req.Back, req.Tags) {
		httpErr(w, http.StatusNotFound, "card not found")
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCardDelete(w http.ResponseWriter, r *http.Request) {
	s.store.DeleteCard(r.PathValue("id"))
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCardReview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Grade int `json:"grade"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if req.Grade < 0 || req.Grade > 5 {
		httpErr(w, http.StatusBadRequest, "grade must be 0..5")
		return
	}
	card, err := s.store.Review(id, req.Grade)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	jsonResp(w, http.StatusOK, card)
}

// ---- generation ----

func (s *Server) handleGenerateFlashcards(w http.ResponseWriter, r *http.Request) {
	s.generateQualityCards(w, r)
}

func (s *Server) handleGenerateNotes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID    string `json:"set_id"`
		SourceID string `json:"source_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.SetID == "" {
		httpErr(w, http.StatusBadRequest, "set_id required")
		return
	}
	if _, ok := s.store.GetSet(req.SetID); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	if set, _ := s.store.GetSet(req.SetID); set.VaultNote != "" {
		httpErr(w, http.StatusConflict, "edit the linked Obsidian note instead")
		return
	}
	content := s.genContent(req.SetID, req.SourceID)
	if strings.TrimSpace(content) == "" {
		httpErr(w, http.StatusBadRequest, "no content in this set")
		return
	}

	system := `You write concise, scannable study notes. Reply ONLY with valid JSON, no markdown fences:
{"title":"short title","body":"markdown note with bullet points and a short 'Key points' list at the end"}`
	result, err := s.llm.Chat(r.Context(), system, "Write a study note from this material:\n\n"+content)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, "LLM unavailable")
		return
	}
	var parsed struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := parseJSON(result, &parsed); err != nil || strings.TrimSpace(parsed.Body) == "" {
		httpErr(w, http.StatusInternalServerError, "could not generate note")
		return
	}
	note := s.store.AddNote(req.SetID, parsed.Title, parsed.Body)
	jsonResp(w, http.StatusOK, note)
}

func (s *Server) handleGenerateQuiz(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID    string `json:"set_id"`
		SourceID string `json:"source_id"`
		Count    int    `json:"count"`
	}
	if err := decodeJSON(r, &req); err != nil || req.SetID == "" {
		httpErr(w, http.StatusBadRequest, "set_id required")
		return
	}
	if _, ok := s.store.GetSet(req.SetID); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	content := s.genContent(req.SetID, req.SourceID)
	if strings.TrimSpace(content) == "" {
		httpErr(w, http.StatusBadRequest, "no content in this set")
		return
	}
	if req.Count <= 0 || req.Count > 20 {
		req.Count = 5
	}

	system := `You generate quiz questions. Reply ONLY with valid JSON, no markdown fences:
{"questions":[{"question":"...","answer":"model answer","options":["a","b","c","d"]}]}
Rules: options may be empty for open-ended questions; prefer application and understanding over recall.`
	result, err := s.llm.Chat(r.Context(), system,
		fmt.Sprintf("Generate %d quiz questions from this material:\n\n%s", req.Count, content))
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, "LLM unavailable")
		return
	}
	var parsed struct {
		Questions []map[string]any `json:"questions"`
	}
	if err := parseJSON(result, &parsed); err != nil || len(parsed.Questions) == 0 {
		httpErr(w, http.StatusInternalServerError, "could not generate quiz")
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"questions": parsed.Questions})
}

func (s *Server) handleQuizCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Question   string `json:"question"`
		Answer     string `json:"answer"`
		UserAnswer string `json:"user_answer"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Question == "" {
		httpErr(w, http.StatusBadRequest, "question required")
		return
	}
	system := `Evaluate the learner's answer. Reply ONLY with valid JSON:
{"correct":bool,"feedback":"brief explanation of what was right or missing"}`
	result, err := s.llm.Chat(r.Context(), system,
		fmt.Sprintf("Question: %s\nModel answer: %s\nLearner answer: %s", req.Question, req.Answer, req.UserAnswer))
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, "LLM unavailable")
		return
	}
	var eval struct {
		Correct  bool   `json:"correct"`
		Feedback string `json:"feedback"`
	}
	if err := parseJSON(result, &eval); err != nil {
		eval.Feedback = result
	}
	jsonResp(w, http.StatusOK, eval)
}

func (s *Server) handleTutor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID   string `json:"set_id"`
		Message string `json:"message"`
	}
	if err := decodeJSON(r, &req); err != nil || req.SetID == "" || strings.TrimSpace(req.Message) == "" {
		httpErr(w, http.StatusBadRequest, "set_id and message required")
		return
	}
	if _, ok := s.store.GetSet(req.SetID); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	content := truncate(s.store.CombinedText(req.SetID), maxGenContent)
	system := `You are Diamond, a study tutor grounded in the learner's material. Answer using the material where possible; if the material does not cover the question, say so clearly and give general help. Be concise and helpful.`
	user := "Material:\n" + content + "\n\nQuestion: " + req.Message
	result, err := s.llm.Chat(r.Context(), system, user)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, "LLM unavailable")
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"response": result})
}

// registerWeb wires the study-app API routes onto the mux.
func (s *Server) registerWeb() {
	s.mux.HandleFunc("GET /api/areas/{area}/cards", s.handleAreaCards)
	s.mux.HandleFunc("POST /api/areas/{area}/generate", s.handleAreaGenerate)
	s.mux.HandleFunc("POST /api/areas/{area}/regenerate", s.handleAreaRegenerate)
	s.mux.HandleFunc("PUT /api/areas/{area}/goal", s.handleAreaGoal)
	s.mux.HandleFunc("GET /api/areas", s.handleAreas)
	s.mux.HandleFunc("POST /api/questions", s.handleQuestions)
	s.mux.HandleFunc("GET /api/topics", s.handleTopics)
	s.mux.HandleFunc("POST /api/topics", s.handleTopicCreate)
	s.mux.HandleFunc("GET /api/topics/{id}", s.handleTopicGet)
	s.mux.HandleFunc("PUT /api/topics/{id}/note", s.handleNoteSave)
	s.mux.HandleFunc("POST /api/topics/{id}/link", s.handleLinkOlderSet)
	// sets
	s.mux.HandleFunc("GET /api/sets", s.handleSetsList)
	s.mux.HandleFunc("POST /api/sets", s.handleSetsCreate)
	s.mux.HandleFunc("GET /api/sets/{id}", s.handleSetsGet)
	s.mux.HandleFunc("PATCH /api/sets/{id}", s.handleSetsUpdate)
	s.mux.HandleFunc("DELETE /api/sets/{id}", s.handleSetsDelete)

	// sources
	s.mux.HandleFunc("POST /api/sources", s.handleSourceAdd)
	s.mux.HandleFunc("POST /api/sources/upload", s.handleSourceUpload)
	s.mux.HandleFunc("POST /api/sources/uploads", s.handleSourceUploads)
	s.mux.HandleFunc("GET /api/sources/{id}/file", s.handleResourceFile)
	s.mux.HandleFunc("POST /api/topics/{id}/resources/index", s.handleResourceIndex)
	s.mux.HandleFunc("DELETE /api/sources/{id}", s.handleSourceDelete)

	// notes
	s.mux.HandleFunc("POST /api/notes", s.handleNoteAdd)
	s.mux.HandleFunc("PATCH /api/notes/{id}", s.handleNoteUpdate)
	s.mux.HandleFunc("DELETE /api/notes/{id}", s.handleNoteDelete)

	// cards
	s.mux.HandleFunc("POST /api/cards", s.handleCardAdd)
	s.mux.HandleFunc("PATCH /api/cards/{id}", s.handleCardUpdate)
	s.mux.HandleFunc("DELETE /api/cards/{id}", s.handleCardDelete)
	s.mux.HandleFunc("POST /api/cards/{id}/review", s.handleCardReview)
	s.mux.HandleFunc("POST /api/cards/{id}/feedback", s.handleCardFeedback)
	s.mux.HandleFunc("POST /api/cards/{id}/revise", s.handleCardRevise)
	s.mux.HandleFunc("POST /api/cards/{id}/export", s.handleVaultExport)
	s.mux.HandleFunc("GET /api/vault/decks", s.handleDecks)
	s.mux.HandleFunc("POST /api/vault/import", s.handleVaultImport)

	// generation
	s.mux.HandleFunc("POST /api/generate/flashcards", s.handleGenerateFlashcards)
	s.mux.HandleFunc("POST /api/generate/notes", s.handleGenerateNotes)
	s.mux.HandleFunc("POST /api/generate/quiz", s.handleGenerateQuiz)
	s.mux.HandleFunc("POST /api/quiz/check", s.handleQuizCheck)
	s.mux.HandleFunc("POST /api/tutor", s.handleTutor)
}

// ---- generation helpers ----

var frWords = map[string]bool{
	"le": true, "la": true, "les": true, "un": true, "une": true, "des": true,
	"du": true, "de": true, "et": true, "est": true, "sont": true, "dans": true,
	"pour": true, "que": true, "qui": true, "ce": true, "cette": true, "il": true,
	"elle": true, "je": true, "vous": true, "nous": true, "avec": true, "au": true,
	"aux": true, "ne": true, "pas": true, "se": true, "sur": true, "par": true,
	"plus": true, "ou": true, "mais": true, "comme": true, "tout": true, "sans": true,
}

var enWords = map[string]bool{
	"the": true, "a": true, "an": true, "and": true, "or": true, "of": true,
	"to": true, "in": true, "is": true, "are": true, "for": true, "with": true,
	"this": true, "that": true, "it": true, "you": true, "we": true, "they": true,
	"be": true, "as": true, "on": true, "by": true, "at": true, "not": true,
	"have": true, "has": true, "from": true, "which": true, "what": true,
}

func isWordChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
		(r >= 'à' && r <= 'ÿ') || (r >= 'ā' && r <= 'ž')
}

// detectLang returns a coarse language hint ("french", "english", or "auto-detect")
// by counting common stopwords. It only informs the LLM; the model still has the
// final say since it reads the material directly.
func detectLang(text string) string {
	fr, en := 0, 0
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !isWordChar(r) }) {
		if frWords[w] {
			fr++
		}
		if enWords[w] {
			en++
		}
	}
	switch {
	case fr > en && fr >= 3:
		return "french"
	case en > fr && en >= 3:
		return "english"
	default:
		return "auto-detect"
	}
}

// chunkText splits text into roughly equal chunks no larger than max bytes,
// breaking on newlines so ideas are not cut mid-line.
func chunkText(text string, max int) []string {
	var chunks []string
	var cur strings.Builder
	for _, line := range strings.Split(text, "\n") {
		if cur.Len() > 0 && cur.Len()+len(line)+1 > max {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
	}
	if strings.TrimSpace(cur.String()) != "" {
		chunks = append(chunks, cur.String())
	}
	return chunks
}
