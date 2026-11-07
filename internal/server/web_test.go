package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSetDetailIncludesSourcePreviewWithoutFullContent(t *testing.T) {
	s, err := New(Config{DataDir: t.TempDir(), LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.CreateSet("PDF notes")
	content := strings.Repeat("é", 301) + "private remainder"
	s.store.AddSource(set.ID, "pdf", "lecture.pdf", content)

	r := httptest.NewRequest(http.MethodGet, "/api/sets/"+set.ID, nil)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var detail struct {
		Sources []struct {
			Preview string `json:"preview"`
			Content string `json:"content"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Sources) != 1 || detail.Sources[0].Preview != strings.Repeat("é", 300) {
		t.Fatalf("unexpected source preview: %+v", detail.Sources)
	}
	if detail.Sources[0].Content != "" || strings.Contains(w.Body.String(), "private remainder") {
		t.Fatal("set detail exposed full document content")
	}
}
