package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSplitQuestions(t *testing.T) {
	got := splitQuestions("# Header\n1. First question?\n2) Second question?\n- Third question?\n\nplain fourth question?")
	want := []string{"First question?", "Second question?", "Third question?", "plain fourth question?"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("splitQuestions = %#v, want %#v", got, want)
	}
}

func TestQuestionsBecomeAreaScopedCardsWithoutNote(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "An answer to the question."}}}})
	}))
	defer model.Close()
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: t.TempDir(), LLMURL: model.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	text := "# System design question\n1. What happens between tapping Login and seeing your dashboard?\n2. What is vertical scaling?\n\n# Design pattern question\n7. What is a design pattern?\n"
	w := request(t, s, "POST", "/api/questions", map[string]any{"area": "System design", "text": text})
	if w.Code != http.StatusOK {
		t.Fatalf("questions: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Created int `json:"created"`
		Cards   []struct {
			Area string `json:"area"`
		} `json:"cards"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Created != 3 {
		t.Fatalf("created=%d", resp.Created)
	}
	for _, c := range resp.Cards {
		if c.Area != "System design" {
			t.Fatalf("card not area-scoped: %+v", c)
		}
	}
	// The question-only area is listed even though it has no vault note.
	found := false
	for _, a := range s.listAreas() {
		if a.Name == "System design" {
			found = true
		}
	}
	if !found {
		t.Fatal("question-only area not listed")
	}
	// And its cards show up in the area practice view.
	w = request(t, s, "GET", "/api/areas/System%20design/cards", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("area cards: %d", w.Code)
	}
	var cards struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cards); err != nil {
		t.Fatal(err)
	}
	if cards.Total != 3 {
		t.Fatalf("area cards total=%d", cards.Total)
	}
}

func TestRawSourcesIncludeInbox(t *testing.T) {
	vault := t.TempDir()
	dir := filepath.Join(vault, "02_Resources")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "raw-2026-11-01.md"), []byte("# RAW\n\nAn idea about caching."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("not a raw file"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	sources := s.rawSources()
	if len(sources) != 1 || sources[0].Title != "raw-2026-11-01.md" {
		t.Fatalf("rawSources = %+v", sources)
	}
}

func TestAreaGoalPersistsAndReachesGeneration(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if !strings.Contains(req.Messages[1].Content, "Prepare me for a jury") {
			t.Errorf("goal not injected into prompt: %q", req.Messages[1].Content)
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Answer."}}}})
	}))
	defer model.Close()
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: t.TempDir(), LLMURL: model.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	w := request(t, s, "PUT", "/api/areas/PFA/goal", map[string]any{"goal": "Prepare me for a jury defence"})
	if w.Code != http.StatusOK {
		t.Fatalf("goal: %d %s", w.Code, w.Body.String())
	}
	w = request(t, s, "GET", "/api/areas/PFA/cards", nil)
	var cards struct {
		Goal string `json:"goal"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cards); err != nil {
		t.Fatal(err)
	}
	if cards.Goal != "Prepare me for a jury defence" {
		t.Fatalf("goal=%q", cards.Goal)
	}
	w = request(t, s, "POST", "/api/questions", map[string]any{"area": "PFA", "text": "What is the goal of this project?"})
	if w.Code != http.StatusOK {
		t.Fatalf("questions: %d %s", w.Code, w.Body.String())
	}
}
