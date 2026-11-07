package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeVaultNote(t *testing.T, vault, area, kind, name, body string) string {
	t.Helper()
	dir := filepath.Join(vault, "01_Areas", area, kind)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".md")
	content := "---\nid: " + name + "\ntype: conceptual\narea: " + area + "\n---\n\n# What is it\n\n" + body + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join("01_Areas", area, kind, name+".md")
}

func TestTopicsListAndVaultNoteLifecycle(t *testing.T) {
	vault := t.TempDir()
	rel := writeVaultNote(t, vault, "Go", "concepts", "Channels", "Channels pass values between goroutines.")
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}

	w := request(t, s, "GET", "/api/topics", nil)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	var list struct {
		Topics []vaultTopic `json:"topics"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Topics) != 1 || list.Topics[0].Area != "Go" || list.Topics[0].Title != "Channels" {
		t.Fatalf("topics: %+v", list.Topics)
	}

	w = request(t, s, "GET", "/api/topics/"+list.Topics[0].ID, nil)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	if info, err := os.Stat(filepath.Join(vault, "02_Resources", "Go")); err != nil || !info.IsDir() {
		t.Fatalf("shared root resource directory missing: %v", err)
	}
	var detail struct {
		VaultNote map[string]string `json:"vault_note"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.VaultNote["path"] != rel || !strings.Contains(detail.VaultNote["body"], "Channels pass values") || detail.VaultNote["etag"] == "" {
		t.Fatalf("vault_note: %+v", detail.VaultNote)
	}

	// A stale ETag must not overwrite a note changed elsewhere.
	stale := request(t, s, "PUT", "/api/topics/"+list.Topics[0].ID+"/note", map[string]any{"body": "new", "etag": "stale"})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale write: %d", stale.Code)
	}

	good := request(t, s, "PUT", "/api/topics/"+list.Topics[0].ID+"/note", map[string]any{"body": "# What is it\n\nChannels block when full.", "etag": detail.VaultNote["etag"]})
	if good.Code != http.StatusOK {
		t.Fatalf("save: %d %s", good.Code, good.Body.String())
	}
	written, err := os.ReadFile(filepath.Join(vault, rel))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "Channels block when full.") || !strings.Contains(string(written), "id: Channels") {
		t.Fatalf("note content lost frontmatter: %s", written)
	}
}

func TestTopicCreateWritesVaultGrammar(t *testing.T) {
	vault := t.TempDir()
	writeVaultNote(t, vault, "Go", "concepts", "Existing", "seed")
	s, err := New(Config{DataDir: t.TempDir(), VaultDir: vault, LLMURL: "http://localhost"})
	if err != nil {
		t.Fatal(err)
	}
	w := request(t, s, "POST", "/api/topics", map[string]any{"area": "Go", "kind": "concepts", "title": "Interfaces"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	content, err := os.ReadFile(filepath.Join(vault, "01_Areas", "Go", "concepts", "Interfaces.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	for _, want := range []string{"id: Interfaces", "type: conceptual", "area: Go", "# What is it", "# What still confuses me"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}

	// Duplicate titles must not clobber an existing note.
	w = request(t, s, "POST", "/api/topics", map[string]any{"area": "Go", "kind": "concepts", "title": "Interfaces"})
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate create: %d", w.Code)
	}
}

// TestOCRScannedPDF exercises the OCR fallback end-to-end using the local
// Tesseract engine and a generated image-only PDF. It skips when OCR is absent.
func TestOCRScannedPDF(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	script := `
import sys
from PIL import Image, ImageDraw, ImageFont
font = None
for p in ("/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
          "/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf"):
    try:
        font = ImageFont.truetype(p, 96); break
    except Exception:
        pass
img = Image.new('RGB', (1600, 400), 'white')
d = ImageDraw.Draw(img)
d.text((60, 140), "Goroutines are concurrent", fill='black', font=font)
img.save(sys.argv[1])
`
	if err := os.WriteFile(filepath.Join(dir, "mk.py"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	png := filepath.Join(dir, "page.png")
	cmd := exec.Command("python3", filepath.Join(dir, "mk.py"), png)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("PIL unavailable: %v: %s", err, output)
	}
	pdfPath := filepath.Join(dir, "scanned.pdf")
	// Match the image aspect ratio so the text is not distorted before OCR.
	if output, err := exec.Command("python3", "-c", "import sys; from reportlab.pdfgen import canvas; c=canvas.Canvas(sys.argv[1], pagesize=(800,200)); c.drawImage(sys.argv[2],0,0,800,200); c.save()", pdfPath, png).CombinedOutput(); err != nil {
		t.Skipf("reportlab unavailable: %v: %s", err, output)
	}
	data, err := os.ReadFile(pdfPath)
	if err != nil {
		t.Fatal(err)
	}
	// A pure-image PDF has no embedded text layer.
	if layer, _ := extractPDF(data); strings.TrimSpace(layer) != "" {
		t.Skip("fixture unexpectedly has a text layer")
	}
	text, err := ocrPDF(context.Background(), data)
	if err != nil {
		t.Skipf("OCR engine unavailable: %v", err)
	}
	if !strings.Contains(strings.ToLower(text), "goroutines") && !strings.Contains(strings.ToLower(text), "concurrent") {
		t.Fatalf("OCR did not recover the text: %q", text)
	}
}
