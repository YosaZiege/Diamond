package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func request(t *testing.T, s *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var in bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&in).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, &in)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestQualityGenerationAcrossSourcesAndDuplicateFiltering(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		passage := req.Messages[1].Content
		front := "What do goroutines do?"
		if strings.Contains(passage, "Les canaux") {
			front = "À quoi servent les canaux ?"
		}
		cards := map[string]any{"cards": []map[string]any{
			{"front": front, "back": "Answer", "evidence": ""},
			{"front": "Shared question across sources?", "back": "Answer", "evidence": ""},
		}}
		b, _ := json.Marshal(cards)
		json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": string(b)}}}})
	}))
	defer llm.Close()
	dataDir := t.TempDir()
	s, err := New(Config{DataDir: dataDir, VaultDir: t.TempDir(), LLMURL: llm.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.CreateSet("study")
	s.store.AddSource(set.ID, "text", "English", "goroutines are concurrent")
	s.store.AddSource(set.ID, "text", "French", "Les canaux synchronisent les tâches")
	w := request(t, s, "POST", "/api/generate/flashcards", map[string]any{"set_id": set.ID, "count": 100})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var response struct {
		Created  int `json:"created"`
		Rejected int `json:"rejected"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	// One card per source (English + French) plus one shared card that appears
	// in both and is deduplicated, so 3 created and 1 rejected.
	if response.Created != 3 || response.Rejected != 1 {
		t.Fatalf("response: %+v", response)
	}
	for _, source := range s.store.ListSources(set.ID) {
		if source.NextRune == 0 {
			t.Fatal("source progress was not recorded")
		}
	}
	reloaded, err := New(Config{DataDir: dataDir, VaultDir: t.TempDir(), LLMURL: llm.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range reloaded.store.ListSources(set.ID) {
		if source.NextRune == 0 {
			t.Fatal("source progress was not persisted")
		}
	}
	w = request(t, s, "POST", "/api/generate/flashcards", map[string]any{"set_id": set.ID})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "all current passages have been studied") {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(s.store.ListCards(set.ID)) != 3 {
		t.Fatal("regeneration duplicated existing cards")
	}
}

func TestPassageChunksContinuePastFirstWindow(t *testing.T) {
	material := strings.Repeat("é", maxSourceRunes+5)
	chunks, limited := passageChunks(material, 0)
	if !limited || len(chunks) != 6 {
		t.Fatalf("first window: chunks=%d limited=%v", len(chunks), limited)
	}
	chunks, limited = passageChunks(material, maxSourceRunes)
	if limited || len(chunks) != 1 || chunks[0] != strings.Repeat("é", 5) {
		t.Fatal("second window was not the remaining material")
	}
}

func TestBatchUploadExtractsBeforeSaving(t *testing.T) {
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: t.TempDir(), LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.CreateSet("many")
	build := func(secondName string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		m.WriteField("set_id", set.ID)
		for _, f := range []string{"one.txt", secondName} {
			part, _ := m.CreateFormFile("files", f)
			part.Write([]byte("One useful fact"))
		}
		m.Close()
		r := httptest.NewRequest("POST", "/api/sources/uploads", &body)
		r.Header.Set("Content-Type", m.FormDataContentType())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := build("bad.bin"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d: %s", w.Code, w.Body.String())
	}
	if got := len(s.store.ListSources(set.ID)); got != 0 {
		t.Fatalf("partial batch saved: %d", got)
	}
	if w := build("two.md"); w.Code != http.StatusCreated {
		t.Fatalf("status=%d: %s", w.Code, w.Body.String())
	}
	if got := len(s.store.ListSources(set.ID)); got != 2 {
		t.Fatalf("sources=%d", got)
	}
}

func TestVaultImportReviseAndSyncPreservesAnkiID(t *testing.T) {
	vault := t.TempDir()
	deckDir := filepath.Join(vault, "01_Areas", "Go", "flashcards")
	if err := os.MkdirAll(deckDir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(deckDir, "go-flashcards.md")
	original := "TARGET DECK: Go\n\nSTART\nBasic\nWhat does defer do?\nBack:\nRuns after return\nTags: #go\n<!--ID: 12345-->\nEND\n"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.CreateSet("Go")
	if w := request(t, s, "POST", "/api/vault/import", map[string]any{"set_id": set.ID, "area": "..", "file": "go-flashcards.md"}); w.Code != http.StatusBadRequest {
		t.Fatalf("vault path escape was accepted: %d", w.Code)
	}
	w := request(t, s, "POST", "/api/vault/import", map[string]any{"set_id": set.ID, "area": "Go", "file": "go-flashcards.md", "as_source": true})
	if w.Code != 200 || len(s.store.ListCards(set.ID)) != 1 {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	w = request(t, s, "POST", "/api/vault/import", map[string]any{"set_id": set.ID, "area": "Go", "file": "go-flashcards.md", "as_source": true})
	if len(s.store.ListCards(set.ID)) != 1 {
		t.Fatal("duplicate import")
	}
	if len(s.store.ListSources(set.ID)) != 1 {
		t.Fatal("import duplicated the deck source")
	}
	card := s.store.ListCards(set.ID)[0]
	s.store.UpdateCard(card.ID, "When does defer execute?", "After the enclosing function returns", []string{"go"})
	w = request(t, s, "POST", "/api/cards/"+card.ID+"/export", map[string]any{"area": "Go", "file": "go-flashcards.md"})
	if w.Code != 200 {
		t.Fatalf("sync: %d %s", w.Code, w.Body.String())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "<!--ID: 12345-->") || !strings.Contains(string(b), "When does defer execute?") || strings.Count(string(b), "START\n") != 1 {
		t.Fatalf("vault content: %s", b)
	}
	if len(parseVaultCards(string(b))) != 1 {
		t.Fatal("updated block not readable")
	}
	// A new Diamond card can be promoted once, then edited and synced without
	// duplicating the Anki note or generating a fake plugin ID.
	newCard := s.store.AddCard(set.ID, "Why use channels?", "To communicate", []string{"go"})
	w = request(t, s, "POST", "/api/cards/"+newCard.ID+"/export", map[string]string{"area": "Go", "file": "go-flashcards.md"})
	if w.Code != 200 {
		t.Fatalf("append: %d %s", w.Code, w.Body.String())
	}
	s.store.UpdateCard(newCard.ID, "Why use channels in Go?", "To communicate safely", []string{"go"})
	w = request(t, s, "POST", "/api/cards/"+newCard.ID+"/export", map[string]string{"area": "Go", "file": "go-flashcards.md"})
	if w.Code != 200 {
		t.Fatalf("re-sync: %d %s", w.Code, w.Body.String())
	}
	b, _ = os.ReadFile(path)
	if strings.Count(string(b), "START\n") != 2 || strings.Count(string(b), "<!--ID: 12345-->") != 1 || !strings.Contains(string(b), "Why use channels in Go?") {
		t.Fatalf("new-card sync duplicated or lost a block: %s", b)
	}
}

func TestFeedbackRevisionUsesImportedAnswerAndMarksSyncNeeded(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := json.Marshal(map[string]string{"front": "When does defer run?", "back": "After the function returns", "evidence": "Runs after return"})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(b)}}}})
	}))
	defer model.Close()
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: t.TempDir(), LLMURL: model.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.CreateSet("Go")
	c := s.store.AddCard(set.ID, "What does defer do?", "Runs after return", nil)
	s.store.LinkCard(c.ID, "01_Areas/Go/flashcards/go-flashcards.md", "123")
	w := request(t, s, "POST", "/api/cards/"+c.ID+"/feedback", map[string]string{"reason": "Too vague"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(t, s, "POST", "/api/cards/"+c.ID+"/revise", map[string]string{})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	c, _ = s.store.GetCard(c.ID)
	if c.Front != "When does defer run?" || !c.SyncNeeded || c.Feedback != "" {
		t.Fatalf("card not revised: %+v", c)
	}
}
