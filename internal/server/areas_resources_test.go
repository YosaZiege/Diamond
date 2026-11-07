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

func TestAreaCardsIncludeTopicsAndAnkiWithoutCreatingAnotherSet(t *testing.T) {
	vault := t.TempDir()
	a := writeVaultNote(t, vault, "Backend", "concepts", "Api", "An API exposes resources.")
	writeVaultNote(t, vault, "Backend", "concepts", "Serialization", "Serialization encodes data.")
	deckDir := filepath.Join(vault, "01_Areas", "Backend", "flashcards")
	if err := os.MkdirAll(deckDir, 0755); err != nil {
		t.Fatal(err)
	}
	content := "TARGET DECK: Backend\n\nSTART\nBasic\nWhy are APIs useful?\nBack:\nThey let clients request resources.\nTags: #backend\nEND\n"
	if err := os.WriteFile(filepath.Join(deckDir, "backend-flashcards.md"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.EnsureVaultSet(topicID(a), "Backend / Api", a)
	s.store.AddCard(set.ID, "What is an API?", "A contract for resources", nil)
	legacy := s.store.CreateSet("Backend")
	s.store.AddCard(legacy.ID, "Why are APIs useful?", "duplicate from Anki", nil)
	w := request(t, s, "GET", "/api/areas/Backend/cards", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d %s", w.Code, w.Body.String())
	}
	var response struct {
		Total int        `json:"total"`
		Cards []areaCard `json:"cards"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Total != 2 || len(response.Cards) != 2 {
		t.Fatalf("cards=%+v", response.Cards)
	}
	if len(s.store.ListSets()) != 2 {
		t.Fatal("area view created an extra study set")
	}
}

func TestResourcesStoredAtVaultRootGroupedByAreaAndTitle(t *testing.T) {
	vault := t.TempDir()
	rel := writeVaultNote(t, vault, "Backend", "concepts", "Api", "Contracts support clients.")
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.EnsureVaultSet(topicID(rel), "Backend / Api", rel)
	w := request(t, s, "POST", "/api/sources", map[string]string{"set_id": set.ID, "title": "Lecture", "content": "An API uses requests."})
	if w.Code != http.StatusCreated {
		t.Fatalf("source: %d %s", w.Code, w.Body.String())
	}
	src := s.store.ListSources(set.ID)[0]
	wantDir := filepath.Join("02_Resources", "Backend")
	if filepath.Dir(src.ResourcePath) != wantDir || !strings.HasPrefix(filepath.Base(src.ResourcePath), "Api -- ") {
		t.Fatalf("resource stored outside area root: %q", src.ResourcePath)
	}
	if got, err := os.ReadFile(filepath.Join(vault, src.ResourcePath)); err != nil || string(got) != "An API uses requests." {
		t.Fatalf("resource content: %q %v", got, err)
	}
	// Files dropped manually into the shared directory can be indexed for a
	// specific title without moving them beside its concept note.
	manual := "Api -- Guide.txt"
	if err := os.WriteFile(filepath.Join(vault, wantDir, manual), []byte("An API contract defines requests."), 0644); err != nil {
		t.Fatal(err)
	}
	w = request(t, s, "POST", "/api/topics/"+topicID(rel)+"/resources/index", map[string]any{"name": manual})
	if w.Code != http.StatusCreated {
		t.Fatalf("index: %d %s", w.Code, w.Body.String())
	}
	if len(s.store.ListSources(set.ID)) != 2 {
		t.Fatal("manual resource not indexed")
	}
	w = request(t, s, "GET", "/api/topics/"+topicID(rel), nil)
	var detail struct {
		Dir   string         `json:"resource_dir"`
		Files []areaResource `json:"resource_files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Dir != wantDir || len(detail.Files) != 2 || !detail.Files[0].Linked || !detail.Files[1].Linked {
		t.Fatalf("resource listing: %+v", detail)
	}
	// Unlinking a source never removes the original file from Obsidian.
	w = request(t, s, "DELETE", "/api/sources/"+src.ID, nil)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	if _, err := os.Stat(filepath.Join(vault, src.ResourcePath)); err != nil {
		t.Fatal("vault resource deleted:", err)
	}
}

func TestBatchUploadKeepsOriginalFilesInSharedAreaDirectory(t *testing.T) {
	vault := t.TempDir()
	rel := writeVaultNote(t, vault, "Backend", "concepts", "Api", "Requests carry data.")
	dataDir := t.TempDir()
	s, err := New(Config{DataDir: dataDir, VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.EnsureVaultSet(topicID(rel), "Backend / Api", rel)
	upload := func() *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("set_id", set.ID)
		for _, name := range []string{"guide.txt", "notes.md"} {
			file, err := form.CreateFormFile("files", name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = file.Write([]byte("A request has headers."))
		}
		_ = form.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/sources/uploads", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for i := 0; i < 2; i++ {
		if w := upload(); w.Code != http.StatusCreated {
			t.Fatalf("upload %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	sources := s.store.ListSources(set.ID)
	if len(sources) != 4 {
		t.Fatalf("sources=%d", len(sources))
	}
	paths := map[string]bool{}
	for _, src := range sources {
		if paths[src.ResourcePath] || filepath.Dir(src.ResourcePath) != filepath.Join("02_Resources", "Backend") {
			t.Fatalf("colliding or misplaced resource: %q", src.ResourcePath)
		}
		paths[src.ResourcePath] = true
		b, err := os.ReadFile(filepath.Join(vault, src.ResourcePath))
		if err != nil || string(b) != "A request has headers." {
			t.Fatalf("original lost: %v %q", err, b)
		}
	}
	reloaded, err := New(Config{DataDir: dataDir, VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range reloaded.store.ListSources(set.ID) {
		if src.ResourcePath == "" {
			t.Fatal("lost resource link on restart")
		}
	}
}

func TestCrossOriginCannotWriteVaultResources(t *testing.T) {
	vault := t.TempDir()
	rel := writeVaultNote(t, vault, "Backend", "concepts", "Api", "Requests carry data.")
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.store.EnsureVaultSet(topicID(rel), "Backend / Api", rel)
	body := `{"set_id":"` + set.ID + `","title":"notes","content":"private material"}`
	r := httptest.NewRequest(http.MethodPost, "http://localhost:7332/api/sources", strings.NewReader(body))
	r.Header.Set("Origin", "https://other.example")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || len(s.store.ListSources(set.ID)) != 0 {
		t.Fatalf("cross-origin write permitted: %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "http://localhost:7332/api/sources", strings.NewReader(body))
	r.Header.Set("Origin", "http://localhost:7332")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("same-origin write rejected: %d %s", w.Code, w.Body.String())
	}
}

func TestAreaGeneratePullsFullDirectoryAndTagsArea(t *testing.T) {
	vault := t.TempDir()
	writeVaultNote(t, vault, "Devops", "concepts", "Devops", "Containers package applications.")
	writeVaultNote(t, vault, "Devops", "procedures", "CI Pipeline", "A pipeline builds and tests code.")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		passage := req.Messages[1].Content
		front, quote := "What packages applications?", "Containers package applications"
		if strings.Contains(passage, "pipeline builds") {
			front, quote = "What does a pipeline do?", "A pipeline builds and tests code"
		}
		b, _ := json.Marshal(map[string]any{"cards": []any{map[string]any{"front": front, "back": "Short answer", "evidence": quote}}})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(b)}}}})
	}))
	defer model.Close()
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: model.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	w := request(t, s, "POST", "/api/areas/Devops/generate", map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("generate: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Created int `json:"created"`
		Cards   []struct {
			Area string   `json:"area"`
			Tags []string `json:"tags"`
		} `json:"cards"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Created != 2 || len(resp.Cards) != 2 {
		t.Fatalf("created=%d cards=%+v", resp.Created, resp.Cards)
	}
	for _, c := range resp.Cards {
		if c.Area != "Devops" {
			t.Fatalf("card not area-scoped: %+v", c)
		}
	}
}

func TestAreaRegenerateClearsAndRegenerates(t *testing.T) {
	vault := t.TempDir()
	writeVaultNote(t, vault, "Backend", "concepts", "Backend", "Containers package applications.")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := json.Marshal(map[string]any{"cards": []any{map[string]any{"front": "What packages applications?", "back": "Containers", "evidence": ""}}})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(b)}}}})
	}))
	defer model.Close()
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: model.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if w := request(t, s, "POST", "/api/areas/Backend/generate", map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("generate: %d %s", w.Code, w.Body.String())
	}
	w := request(t, s, "POST", "/api/areas/Backend/regenerate", map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("regenerate: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Cleared int `json:"cleared"`
		Created int `json:"created"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Cleared != 1 || resp.Created != 1 {
		t.Fatalf("resp=%+v", resp)
	}
	w = request(t, s, "GET", "/api/areas/Backend/cards", nil)
	var cards struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cards); err != nil {
		t.Fatal(err)
	}
	if cards.Total != 1 {
		t.Fatalf("area cards=%d", cards.Total)
	}
}
