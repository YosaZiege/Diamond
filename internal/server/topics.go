package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yosa/diamond/internal/store"
)

type vaultTopic struct {
	ID    string `json:"id"`
	Area  string `json:"area"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

var noteWrite sync.Mutex

func topicID(path string) string {
	h := sha256.Sum256([]byte(path))
	return "v-" + hex.EncodeToString(h[:8])
}

// Only markdown notes in the vault's knowledge folders are topics; kanban,
// flashcard and template files do not turn into study topics.
func (s *Server) topics() []vaultTopic {
	areas, err := os.ReadDir(filepath.Join(s.vaultDir, "01_Areas"))
	if err != nil {
		return []vaultTopic{}
	}
	linked := map[string]string{}
	for _, set := range s.store.ListSets() {
		if set.VaultNote != "" {
			linked[set.VaultNote] = set.ID
		}
	}
	var result []vaultTopic
	for _, area := range areas {
		if !area.IsDir() {
			continue
		}
		for _, kind := range []string{"concepts", "procedures", "references"} {
			dir := filepath.Join(s.vaultDir, "01_Areas", area.Name(), kind)
			files, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, f := range files {
				if !f.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(f.Name()), ".md") {
					continue
				}
				rel := filepath.Join("01_Areas", area.Name(), kind, f.Name())
				id := linked[rel]
				if id == "" {
					id = topicID(rel)
				}
				result = append(result, vaultTopic{ID: id, Area: area.Name(), Kind: kind, Title: strings.TrimSuffix(f.Name(), filepath.Ext(f.Name())), Path: rel})
			}
		}
	}
	return result
}

func (s *Server) lookupTopic(id string) (vaultTopic, bool) {
	for _, topic := range s.topics() {
		if topic.ID == id {
			return topic, true
		}
	}
	return vaultTopic{}, false
}

func (s *Server) handleTopics(w http.ResponseWriter, r *http.Request) {
	var legacy []*store.Set
	for _, set := range s.store.ListSets() {
		if set.VaultNote == "" {
			legacy = append(legacy, set)
		}
	}
	jsonResp(w, http.StatusOK, map[string]any{"topics": s.topics(), "older_sets": legacy})
}

func (s *Server) handleTopicCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Area  string `json:"area"`
		Kind  string `json:"kind"`
		Title string `json:"title"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	validKind := req.Kind == "concepts" || req.Kind == "procedures" || req.Kind == "references"
	title := strings.TrimSpace(req.Title)
	if !validKind || title == "" || len(title) > 100 || title == "." || title == ".." || strings.ContainsAny(title, "/\\\n\r\x00") {
		httpErr(w, http.StatusBadRequest, "choose a note type and a plain title (max 100 characters)")
		return
	}
	validArea := false
	areas, err := os.ReadDir(filepath.Join(s.vaultDir, "01_Areas"))
	if err == nil {
		for _, a := range areas {
			if a.IsDir() && a.Name() == req.Area {
				validArea = true
				break
			}
		}
	}
	if !validArea {
		httpErr(w, http.StatusBadRequest, "choose an existing vault area")
		return
	}
	dir := filepath.Join(s.vaultDir, "01_Areas", req.Area, req.Kind)
	if err := os.MkdirAll(dir, 0755); err != nil {
		httpErr(w, http.StatusInternalServerError, "cannot create note directory")
		return
	}
	rel := filepath.Join("01_Areas", req.Area, req.Kind, title+".md")
	path := filepath.Join(s.vaultDir, rel)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if os.IsExist(err) {
		httpErr(w, http.StatusConflict, "note already exists")
		return
	}
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "cannot create note")
		return
	}
	noteType := map[string]string{"concepts": "conceptual", "procedures": "procedural", "references": "reference"}[req.Kind]
	headings := map[string][]string{
		"concepts":   {"What is it", "Why does it exist", "When do I use it", "How do I use it", "What does it connect to", "What still confuses me"},
		"procedures": {"What is it", "Why it exists", "How do I use it", "Linked Exercises", "Common Traps", "What still confuses me"},
		"references": {"What", "Quick use", "Gotchas", "See also"},
	}[req.Kind]
	content := fmt.Sprintf("---\nid: %s\naliases: []\ntags: []\ntype: %s\narea: %s\ndate: %q\nstatus: draft\nsource: \naudio: []\n---\n\n", yamlScalar(title), noteType, yamlScalar(req.Area), time.Now().Format("2006-01-02"))
	for _, heading := range headings {
		content += "# " + heading + "\n\n"
	}
	_, writeErr := f.WriteString(content)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		httpErr(w, http.StatusInternalServerError, "cannot write note")
		return
	}
	topic := vaultTopic{ID: topicID(rel), Area: req.Area, Kind: req.Kind, Title: title, Path: rel}
	jsonResp(w, http.StatusCreated, topic)
}

func (s *Server) handleTopicGet(w http.ResponseWriter, r *http.Request) {
	topic, ok := s.lookupTopic(r.PathValue("id"))
	if !ok {
		httpErr(w, http.StatusNotFound, "vault note not found")
		return
	}
	// Create the one shared root-level resource directory for this area when
	// the first topic is opened, so files can also be added in Obsidian directly.
	resources := filepath.Join(s.vaultDir, "02_Resources", topic.Area)
	if err := os.MkdirAll(resources, 0755); err != nil {
		httpErr(w, http.StatusInternalServerError, "cannot create area resource directory")
		return
	}
	if info, err := os.Lstat(resources); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		httpErr(w, http.StatusInternalServerError, "area resource directory unavailable")
		return
	}
	set := s.store.EnsureVaultSet(topic.ID, topic.Area+" / "+topic.Title, topic.Path)
	r.SetPathValue("id", set.ID)
	s.handleSetsGet(w, r)
}

func (s *Server) readTopic(path string) (string, error) {
	// Paths only come from the enumerated vault notes, never user input.
	full := filepath.Join(s.vaultDir, path)
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("note unavailable")
	}
	if info.Size() > 2<<20 {
		return "", fmt.Errorf("note exceeds 2 MB")
	}
	data, err := os.ReadFile(full)
	return string(data), err
}

func noteParts(content string) (prefix, body string) {
	if strings.HasPrefix(content, "---\n") {
		if i := strings.Index(content[4:], "\n---\n"); i >= 0 {
			end := 4 + i + len("\n---\n")
			return content[:end], content[end:]
		}
	}
	return "", content
}

func hashNote(content string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:])
}

// yamlScalar returns a YAML-safe plain scalar for a note title or area, quoting
// only when the value contains YAML-significant characters.
func yamlScalar(s string) string {
	if s == "" || s != strings.TrimSpace(s) {
		return quoteJSON(s)
	}
	for _, r := range s {
		switch r {
		case ':', '#', '"', '\'', '[', ']', '{', '}', '&', '*', '!', '|', '>', '%', '@', '`', '\n', '\r', '\t':
			return quoteJSON(s)
		}
	}
	switch s[0] {
	case '-', '?', ',', '~', '^', '/', '\\':
		return quoteJSON(s)
	}
	return s
}

func quoteJSON(s string) string { b, _ := json.Marshal(s); return string(b) }

func (s *Server) topicNote(set *store.Set) (map[string]string, error) {
	content, err := s.readTopic(set.VaultNote)
	if err != nil {
		return nil, err
	}
	_, body := noteParts(content)
	return map[string]string{"path": set.VaultNote, "body": body, "etag": hashNote(content)}, nil
}

func (s *Server) handleNoteSave(w http.ResponseWriter, r *http.Request) {
	topic, ok := s.lookupTopic(r.PathValue("id"))
	if !ok {
		httpErr(w, http.StatusNotFound, "vault note not found")
		return
	}
	var req struct {
		Body string `json:"body"`
		ETag string `json:"etag"`
	}
	if err := decodeJSON(r, &req); err != nil || req.ETag == "" || len(req.Body) > 2<<20 {
		httpErr(w, http.StatusBadRequest, "body and version required (max 2 MB)")
		return
	}
	noteWrite.Lock()
	defer noteWrite.Unlock()
	previous, err := s.readTopic(topic.Path)
	if err != nil {
		httpErr(w, http.StatusNotFound, "note unavailable")
		return
	}
	if hashNote(previous) != req.ETag {
		httpErr(w, http.StatusConflict, "note changed in Obsidian; reload before saving")
		return
	}
	prefix, _ := noteParts(previous)
	updated := prefix + req.Body
	path := filepath.Join(s.vaultDir, topic.Path)
	info, err := os.Stat(path)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "cannot stat note")
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".diamond-note-*.md")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "cannot save note")
		return
	}
	defer os.Remove(tmp.Name())
	_ = tmp.Chmod(info.Mode())
	_, err = tmp.WriteString(updated)
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		httpErr(w, http.StatusInternalServerError, "cannot save note")
		return
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		httpErr(w, http.StatusInternalServerError, "cannot replace note")
		return
	}
	jsonResp(w, http.StatusOK, map[string]string{"etag": hashNote(updated), "body": req.Body})
}

func (s *Server) handleLinkOlderSet(w http.ResponseWriter, r *http.Request) {
	topic, ok := s.lookupTopic(r.PathValue("id"))
	if !ok {
		httpErr(w, http.StatusNotFound, "vault note not found")
		return
	}
	var req struct {
		SetID string `json:"set_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.SetID == "" {
		httpErr(w, http.StatusBadRequest, "set_id required")
		return
	}
	if !s.store.BindLegacySet(req.SetID, topic.ID, topic.Path) {
		httpErr(w, http.StatusConflict, "topic already has material or set already linked")
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"set_id": req.SetID})
}
