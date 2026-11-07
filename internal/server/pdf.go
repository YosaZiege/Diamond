package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	pdf "github.com/dslipak/pdf"
)

const maxUpload = 64 << 20 // 64 MB

// handleSourceUpload accepts a multipart file upload (set_id + file) and
// extracts its text: PDFs are parsed server-side; .txt/.md are read as-is.
func (s *Server) handleSourceUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	if err := r.ParseMultipartForm(maxUpload); err != nil {
		httpErr(w, http.StatusBadRequest, "upload too large or invalid")
		return
	}
	setID := r.FormValue("set_id")
	if _, ok := s.store.GetSet(setID); !ok {
		httpErr(w, http.StatusBadRequest, "set_id required")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpErr(w, http.StatusBadRequest, "file required")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(file)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "could not read file")
		return
	}

	kind, content, err := sourceTextWithOCR(r.Context(), header.Filename, data, r.FormValue("ocr") == "true")
	if err != nil {
		httpErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	set, _ := s.store.GetSet(setID)
	var resourcePath string
	if set.VaultNote != "" {
		resourcePath, err = s.saveResource(set, header.Filename, data)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, "cannot save original resource: "+err.Error())
			return
		}
	}
	src := s.store.AddSource(setID, kind, header.Filename, content)
	if resourcePath != "" {
		s.store.LinkSourceResource(src.ID, resourcePath)
	}
	jsonResp(w, http.StatusCreated, src)
}

func sourceText(name string, data []byte) (kind, content string, err error) {
	return sourceTextWithOCR(context.Background(), name, data, false)
}

func sourceTextWithOCR(ctx context.Context, name string, data []byte, forceOCR bool) (kind, content string, err error) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		kind, content = "pdf", ""
		if !forceOCR {
			content, err = extractPDF(data)
		}
		if forceOCR || err != nil || strings.TrimSpace(content) == "" || strings.ContainsRune(content, '\x00') {
			content, err = ocrPDF(ctx, data)
			if err != nil {
				return "", "", fmt.Errorf("cannot OCR %s: %w", name, err)
			}
			kind = "ocr-pdf"
		}
	case ".txt", ".md", ".markdown":
		kind, content = "markdown", string(data)
	default:
		return "", "", fmt.Errorf("unsupported file type: %s", name)
	}
	if strings.TrimSpace(content) == "" {
		return "", "", fmt.Errorf("empty file: %s", name)
	}
	return kind, content, nil
}

// One request accepts a group of documents; extraction finishes before any
// source is saved so a corrupt PDF does not leave a half-imported batch.
func (s *Server) handleSourceUploads(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	if err := r.ParseMultipartForm(maxUpload); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid or oversized upload")
		return
	}
	id := r.FormValue("set_id")
	if _, ok := s.store.GetSet(id); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) == 0 || len(files) > 12 {
		httpErr(w, http.StatusBadRequest, "select 1 to 12 files")
		return
	}
	type extracted struct {
		name, kind, content string
		original            []byte
		resourcePath        string
	}
	var batch []extracted
	for _, f := range files {
		file, err := f.Open()
		if err != nil {
			httpErr(w, http.StatusBadRequest, "cannot read "+f.Filename)
			return
		}
		data, err := io.ReadAll(file)
		file.Close()
		if err != nil {
			httpErr(w, http.StatusBadRequest, "cannot read "+f.Filename)
			return
		}
		kind, content, err := sourceTextWithOCR(r.Context(), f.Filename, data, r.FormValue("ocr") == "true")
		if err != nil {
			httpErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		batch = append(batch, extracted{name: f.Filename, kind: kind, content: content, original: data})
	}
	set, _ := s.store.GetSet(id)
	if set.VaultNote != "" {
		for i := range batch {
			path, err := s.saveResource(set, batch[i].name, batch[i].original)
			if err != nil {
				for _, x := range batch {
					if x.resourcePath != "" {
						_ = os.Remove(filepath.Join(s.vaultDir, x.resourcePath))
					}
				}
				httpErr(w, http.StatusInternalServerError, "cannot save resources in vault: "+err.Error())
				return
			}
			batch[i].resourcePath = path
		}
	}
	type summary struct{ ID, Title, Kind string }
	var added []summary
	for _, x := range batch {
		src := s.store.AddSource(id, x.kind, x.name, x.content)
		if x.resourcePath != "" {
			s.store.LinkSourceResource(src.ID, x.resourcePath)
		}
		added = append(added, summary{src.ID, src.Title, src.Kind})
	}
	jsonResp(w, http.StatusCreated, map[string]any{"added": added})
}

// extractPDF returns the concatenated plain text of every page in a PDF.
func extractPDF(data []byte) (string, error) {
	reader := bytes.NewReader(data)
	r, err := pdf.NewReader(reader, int64(reader.Len()))
	if err != nil {
		return "", err
	}
	out, err := r.GetPlainText()
	if err != nil {
		return "", err
	}
	text, err := io.ReadAll(out)
	if err != nil {
		return "", err
	}
	return string(text), nil
}
