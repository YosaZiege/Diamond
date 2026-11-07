package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yosa/diamond/internal/store"
)

type areaResource struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Linked bool   `json:"linked"`
}

// One shared directory per vault area. The topic title prefixes the filename,
// so all of an area's resources stay in the vault-root 02_Resources/<Area>.
func (s *Server) resourceDir(set *store.Set) (rel, title string, err error) {
	for _, topic := range s.topics() {
		if topic.Path == set.VaultNote {
			return filepath.Join("02_Resources", topic.Area), topic.Title, nil
		}
	}
	return "", "", fmt.Errorf("topic note no longer exists")
}

func safeResourceName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		if r < 32 || r == ':' || r == '/' || r == '\\' {
			b.WriteByte('-')
		} else {
			b.WriteRune(r)
		}
	}
	clean := strings.Trim(b.String(), " .")
	if len(clean) > 120 {
		clean = strings.ToValidUTF8(clean[:120], "")
	}
	if clean == "" || clean == "." || clean == ".." {
		return "resource"
	}
	return clean
}

func (s *Server) saveResource(set *store.Set, name string, data []byte) (string, error) {
	dir, title, err := s.resourceDir(set)
	if err != nil {
		return "", err
	}
	absDir := filepath.Join(s.vaultDir, dir)
	if err := os.MkdirAll(absDir, 0755); err != nil {
		return "", err
	}
	info, err := os.Lstat(absDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("resource directory unavailable")
	}
	base := safeResourceName(title) + " -- " + safeResourceName(name)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 0; i < 1000; i++ {
		fileName := base
		if i > 0 {
			fileName = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		rel := filepath.Join(dir, fileName)
		f, err := os.OpenFile(filepath.Join(s.vaultDir, rel), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(filepath.Join(s.vaultDir, rel))
			return "", fmt.Errorf("cannot write resource")
		}
		return rel, nil
	}
	return "", fmt.Errorf("too many resources with this name")
}

func (s *Server) resourceInfo(set *store.Set) (string, []areaResource) {
	dir, title, err := s.resourceDir(set)
	if err != nil {
		return "", []areaResource{}
	}
	entries, err := os.ReadDir(filepath.Join(s.vaultDir, dir))
	if err != nil {
		return dir, []areaResource{}
	}
	linked := map[string]bool{}
	for _, src := range s.store.ListSources(set.ID) {
		linked[src.ResourcePath] = true
	}
	files := make([]areaResource, 0)
	prefix := safeResourceName(title) + " -- "
	for _, file := range entries {
		if !file.Type().IsRegular() || !strings.HasPrefix(file.Name(), prefix) {
			continue
		}
		path := filepath.Join(dir, file.Name())
		files = append(files, areaResource{Name: file.Name(), Path: path, Linked: linked[path]})
	}
	return dir, files
}

func (s *Server) handleResourceFile(w http.ResponseWriter, r *http.Request) {
	src, ok := s.store.GetSource(r.PathValue("id"))
	if !ok || src.ResourcePath == "" {
		httpErr(w, http.StatusNotFound, "resource not found")
		return
	}
	set, ok := s.store.GetSet(src.SetID)
	if !ok {
		httpErr(w, http.StatusNotFound, "topic not found")
		return
	}
	dir, _, err := s.resourceDir(set)
	if err != nil || filepath.Dir(src.ResourcePath) != dir {
		httpErr(w, http.StatusNotFound, "resource unavailable")
		return
	}
	path := filepath.Join(s.vaultDir, src.ResourcePath)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		httpErr(w, http.StatusNotFound, "resource unavailable")
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(path)))
	http.ServeFile(w, r, path)
}

// Index an existing vault-root resource after the user drops it into
// 02_Resources/<Area>. No file is copied or modified by this operation.
func (s *Server) handleResourceIndex(w http.ResponseWriter, r *http.Request) {
	topic, ok := s.lookupTopic(r.PathValue("id"))
	if !ok {
		httpErr(w, http.StatusNotFound, "topic not found")
		return
	}
	set := s.store.EnsureVaultSet(topic.ID, topic.Area+" / "+topic.Title, topic.Path)
	var req struct {
		Name string `json:"name"`
		OCR  bool   `json:"ocr"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	dir, title, err := s.resourceDir(set)
	if err != nil || req.Name != filepath.Base(req.Name) || !strings.HasPrefix(req.Name, safeResourceName(title)+" -- ") {
		httpErr(w, http.StatusBadRequest, "choose a resource for this topic")
		return
	}
	rel := filepath.Join(dir, req.Name)
	for _, src := range s.store.ListSources(set.ID) {
		if src.ResourcePath == rel {
			httpErr(w, http.StatusConflict, "resource already indexed")
			return
		}
	}
	path := filepath.Join(s.vaultDir, rel)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxUpload {
		httpErr(w, http.StatusBadRequest, "resource unavailable or oversized")
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "cannot read resource")
		return
	}
	kind, content, err := sourceTextWithOCR(r.Context(), req.Name, data, req.OCR)
	if err != nil {
		httpErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	src := s.store.AddSource(set.ID, kind, req.Name, content)
	s.store.LinkSourceResource(src.ID, rel)
	jsonResp(w, http.StatusCreated, map[string]any{"id": src.ID, "path": rel})
}
