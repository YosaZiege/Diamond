package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	pdf "github.com/dslipak/pdf"
)

const maxOCRPages = 50

func ocrExecutable() (string, []string, error) {
	if override := os.Getenv("DIAMOND_TESSERACT"); override != "" {
		return override, os.Environ(), nil
	}
	if path, err := exec.LookPath("tesseract"); err == nil {
		return path, os.Environ(), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, err
	}
	root := filepath.Join(home, ".local/share/diamond/ocr/usr")
	path := filepath.Join(root, "bin/tesseract")
	if _, err := os.Stat(path); err != nil {
		return "", nil, fmt.Errorf("OCR needs Tesseract (install tesseract-ocr with English/French data)")
	}
	env := append(os.Environ(),
		"LD_LIBRARY_PATH="+filepath.Join(root, "lib/x86_64-linux-gnu")+":"+os.Getenv("LD_LIBRARY_PATH"),
		"TESSDATA_PREFIX="+filepath.Join(root, "share/tesseract-ocr/5/tessdata"))
	return path, env, nil
}

func ocrPDF(ctx context.Context, data []byte) (string, error) {
	engine, env, err := ocrExecutable()
	if err != nil {
		return "", err
	}
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		return "", fmt.Errorf("OCR needs pdftoppm")
	}
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	pages := r.NumPage()
	if pages < 1 || pages > maxOCRPages {
		return "", fmt.Errorf("OCR supports 1–%d pages per file; this PDF has %d", maxOCRPages, pages)
	}
	dir, err := os.MkdirTemp("", "diamond-ocr-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "source.pdf")
	if err := os.WriteFile(input, data, 0600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var text strings.Builder
	for page := 1; page <= pages; page++ {
		prefix := filepath.Join(dir, "page")
		n := strconv.Itoa(page)
		render := exec.CommandContext(ctx, "pdftoppm", "-f", n, "-l", n, "-singlefile", "-scale-to", "1800", "-png", input, prefix)
		if output, err := render.CombinedOutput(); err != nil {
			return "", fmt.Errorf("could not render PDF page %d: %s: %w", page, strings.TrimSpace(string(output)), err)
		}
		image := prefix + ".png"
		cmd := exec.CommandContext(ctx, engine, image, "stdout", "-l", "eng+fra")
		cmd.Env = env
		var out, stderr bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("OCR failed on page %d: %s: %w", page, strings.TrimSpace(stderr.String()), err)
		}
		text.WriteString(fmt.Sprintf("\n\n[Page %d]\n", page))
		text.Write(out.Bytes())
		_ = os.Remove(image)
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", fmt.Errorf("OCR found no readable text")
	}
	return text.String(), nil
}
