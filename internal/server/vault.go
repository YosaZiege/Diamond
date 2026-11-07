package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yosa/diamond/internal/store"
)

// Vault paths are chosen from existing area/flashcards files, never arbitrary
// request paths. The vault's Anki plugin assigns <!--ID: ...--> identifiers.
type vaultDeck struct {
	Area string `json:"area"`
	File string `json:"file"`
}

func (s *Server) decks() []vaultDeck {
	areas, err := os.ReadDir(filepath.Join(s.vaultDir, "01_Areas"))
	if err != nil {
		return []vaultDeck{}
	}
	var decks []vaultDeck
	for _, a := range areas {
		if !a.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(s.vaultDir, "01_Areas", a.Name(), "flashcards"))
		if err != nil {
			continue
		}
		for _, f := range files {
			if !f.IsDir() && strings.HasSuffix(f.Name(), "-flashcards.md") {
				decks = append(decks, vaultDeck{a.Name(), f.Name()})
			}
		}
	}
	return decks
}

func (s *Server) deckPath(area, file string) (rel, abs string, err error) {
	for _, d := range s.decks() {
		if d.Area == area && d.File == file {
			rel = filepath.Join("01_Areas", area, "flashcards", file)
			abs = filepath.Join(s.vaultDir, rel)
			return rel, abs, nil
		}
	}
	return "", "", fmt.Errorf("select an existing vault deck")
}

var ankiBlock = regexp.MustCompile(`(?ms)^START\r?\nBasic\r?\n(.*?)\r?\nBack:\r?\n(.*?)\r?\nTags:\s*([^\n]*)\r?\n(.*?)^END\b`)
var ankiID = regexp.MustCompile(`<!--ID:\s*([0-9]+)\s*-->`)

type vaultCard struct {
	front, back string
	tags        []string
	id, marker  string
	start, end  int
}

func parseVaultCards(text string) []vaultCard {
	var cards []vaultCard
	for _, m := range ankiBlock.FindAllStringSubmatchIndex(text, -1) {
		part := func(i int) string { return text[m[2*i]:m[2*i+1]] }
		front, back := strings.TrimSpace(part(1)), strings.TrimSpace(part(2))
		if front == "" || back == "" {
			continue
		}
		var tags []string
		for _, tag := range strings.Fields(part(3)) {
			if strings.HasPrefix(tag, "#") {
				tags = append(tags, tag)
			}
		}
		c := vaultCard{front: front, back: back, tags: tags, start: m[0], end: m[1]}
		if id := ankiID.FindStringSubmatch(part(4)); id != nil {
			c.id = id[1]
		}
		if marker := regexp.MustCompile(`<!-- diamond-card:([a-f0-9]+) -->`).FindStringSubmatch(part(4)); marker != nil {
			c.marker = marker[1]
		}
		cards = append(cards, c)
	}
	return cards
}

func (s *Server) handleDecks(w http.ResponseWriter, r *http.Request) {
	jsonResp(w, http.StatusOK, map[string]any{"decks": s.decks()})
}

func readDeck(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Size() > 16<<20 {
		return "", fmt.Errorf("deck file too large")
	}
	b, err := os.ReadFile(path)
	return string(b), err
}

func (s *Server) handleVaultImport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID    string `json:"set_id"`
		Area     string `json:"area"`
		File     string `json:"file"`
		AsSource bool   `json:"as_source"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if _, ok := s.store.GetSet(req.SetID); !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	rel, path, err := s.deckPath(req.Area, req.File)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	text, err := readDeck(path)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "could not read deck")
		return
	}
	known := map[string]bool{}
	for _, card := range s.store.ListCards(req.SetID) {
		known[cleanText(card.Front)] = true
		if card.AnkiFile == rel {
			known[card.AnkiID] = true
			known[card.ID] = true
		}
	}
	var imported []store.Card
	for _, c := range parseVaultCards(text) {
		if known[cleanText(c.front)] || c.id != "" && known[c.id] || c.marker != "" && known[c.marker] {
			continue
		}
		imported = append(imported, store.Card{Front: c.front, Back: c.back, Tags: c.tags, AnkiFile: rel, AnkiID: c.id, AnkiFront: c.front})
		known[cleanText(c.front)] = true
		if c.id != "" {
			known[c.id] = true
		}
	}
	created := s.store.AddGroundedCards(req.SetID, imported)
	addedSource := false
	if req.AsSource {
		title := "Anki: " + req.Area + "/" + req.File
		exists := false
		for _, src := range s.store.ListSources(req.SetID) {
			if src.Kind == "anki" && src.Title == title {
				exists = true
				break
			}
		}
		if !exists {
			s.store.AddSource(req.SetID, "anki", title, text)
			addedSource = true
		}
	}
	jsonResp(w, http.StatusOK, map[string]any{"imported": len(created), "added_source": addedSource})
}

func ankiText(c *store.Card, id string) string {
	var tags []string
	for _, tag := range c.Tags {
		tag = strings.TrimPrefix(strings.TrimSpace(tag), "#")
		if tag != "" {
			tags = append(tags, "#"+strings.ReplaceAll(tag, " ", "-"))
		}
	}
	front := strings.TrimSpace(c.Front)
	back := strings.TrimSpace(c.Back)
	// The plugin's START/END parser expects these markers only as delimiters.
	front = strings.ReplaceAll(front, "\n", " ")
	front = strings.ReplaceAll(front, "START", "Start")
	back = strings.ReplaceAll(back, "\nEND", "\nEnd")
	block := fmt.Sprintf("START\nBasic\n%s\nBack:\n%s\nTags: %s\n<!-- diamond-card:%s -->\n", front, back, strings.Join(tags, " "), c.ID)
	if id != "" {
		block += "<!--ID: " + id + "-->\n"
	}
	return block + "END"
}

func (s *Server) handleVaultExport(w http.ResponseWriter, r *http.Request) {
	c, ok := s.store.GetCard(r.PathValue("id"))
	if !ok {
		httpErr(w, http.StatusNotFound, "card not found")
		return
	}
	var req struct{ Area, File string }
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if strings.TrimSpace(c.Front) == "" || strings.TrimSpace(c.Back) == "" {
		httpErr(w, http.StatusBadRequest, "complete the card first")
		return
	}
	if c.AnkiFile != "" {
		req.Area, req.File = filepath.Base(filepath.Dir(filepath.Dir(c.AnkiFile))), filepath.Base(c.AnkiFile)
	}
	rel, path, err := s.deckPath(req.Area, req.File)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	text, err := readDeck(path)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "could not read deck")
		return
	}
	if c.AnkiFile == "" {
		// Do not silently duplicate an existing Anki question.
		for _, old := range parseVaultCards(text) {
			if cleanText(old.front) == cleanText(c.Front) {
				httpErr(w, http.StatusConflict, "question already exists in this deck")
				return
			}
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, "cannot write deck")
			return
		}
		_, err = f.WriteString("\n\n" + ankiText(c, "") + "\n")
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			httpErr(w, http.StatusInternalServerError, "cannot append card")
			return
		}
	} else {
		// Update the exact imported/exported block; retain its plugin-assigned ID.
		var match *vaultCard
		for _, old := range parseVaultCards(text) {
			if c.AnkiID != "" && old.id == c.AnkiID || old.marker == c.ID || c.AnkiID == "" && cleanText(old.front) == cleanText(c.AnkiFront) {
				copy := old
				match = &copy
				break
			}
		}
		if match == nil {
			httpErr(w, http.StatusConflict, "Anki card no longer found; nothing written")
			return
		}
		updated := text[:match.start] + ankiText(c, match.id) + text[match.end:]
		info, err := os.Stat(path)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, "cannot stat deck")
			return
		}
		tmp, err := os.CreateTemp(filepath.Dir(path), ".diamond-*.md")
		if err != nil {
			httpErr(w, http.StatusInternalServerError, "cannot write deck")
			return
		}
		defer os.Remove(tmp.Name())
		_ = tmp.Chmod(info.Mode())
		_, err = tmp.WriteString(updated)
		if closeErr := tmp.Close(); err != nil || closeErr != nil {
			httpErr(w, http.StatusInternalServerError, "cannot write deck")
			return
		}
		if err := os.Rename(tmp.Name(), path); err != nil {
			httpErr(w, http.StatusInternalServerError, "cannot update deck")
			return
		}
	}
	s.store.LinkCard(c.ID, rel, c.AnkiID)
	jsonResp(w, http.StatusOK, map[string]any{"path": rel, "synced": true})
}
