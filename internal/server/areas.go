package server

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yosa/diamond/internal/store"
)

type areaCard struct {
	ID        string `json:"id"`
	Front     string `json:"front"`
	Back      string `json:"back"`
	Topic     string `json:"topic"`
	VaultOnly bool   `json:"vault_only,omitempty"`
}

// An area review is a read-only, ephemeral queue over every linked note in the
// area plus its existing vault Anki deck. It never creates a duplicate set.
func (s *Server) handleAreaCards(w http.ResponseWriter, r *http.Request) {
	area := r.PathValue("area")
	var topics []vaultTopic
	for _, topic := range s.topics() {
		if topic.Area == area {
			topics = append(topics, topic)
		}
	}
	sets := s.store.ListSets()
	byNote := make(map[string]string)
	for _, set := range sets {
		if set.VaultNote != "" {
			byNote[set.VaultNote] = set.ID
		}
	}
	cards := make([]areaCard, 0)
	seen := make(map[string]bool)
	appendSet := func(setID, title string) {
		for _, c := range s.store.ListCards(setID) {
			key := cleanText(c.Front)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			cards = append(cards, areaCard{ID: c.ID, Front: c.Front, Back: c.Back, Topic: title})
		}
	}
	for _, topic := range topics {
		if id := byNote[topic.Path]; id != "" {
			appendSet(id, topic.Title)
		}
	}
	for _, set := range sets {
		if set.VaultNote == "" && strings.EqualFold(set.Name, area) {
			appendSet(set.ID, area)
		}
	}
	for _, deck := range s.decks() {
		if deck.Area != area {
			continue
		}
		_, path, err := s.deckPath(deck.Area, deck.File)
		if err != nil {
			continue
		}
		text, err := readDeck(path)
		if err != nil {
			continue
		}
		for _, c := range parseVaultCards(text) {
			key := cleanText(c.front)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			cards = append(cards, areaCard{ID: topicID(deck.File + "/" + c.front), Front: c.front, Back: c.back, Topic: "Anki / " + deck.File, VaultOnly: true})
		}
	}
	jsonResp(w, http.StatusOK, map[string]any{"area": area, "cards": cards, "total": len(cards), "goal": s.areaGoal(area)})
}

// handleAreaGenerate produces area-scoped flashcards from the whole area
// directory (every note plus every linked resource), rather than one concept.
func (s *Server) handleAreaGenerate(w http.ResponseWriter, r *http.Request) {
	s.generateAreaCards(w, r, r.PathValue("area"), 0)
}

// handleAreaRegenerate wipes existing generated cards and regenerates them from
// the current directory, so stale cards don't hold weight after context changes.
func (s *Server) handleAreaRegenerate(w http.ResponseWriter, r *http.Request) {
	area := r.PathValue("area")
	cleared := 0
	for _, id := range s.areaSetIDs(area) {
		cleared += s.store.ClearGeneratedCards(id)
	}
	s.generateAreaCards(w, r, area, cleared)
}

func (s *Server) generateAreaCards(w http.ResponseWriter, r *http.Request, area string, cleared int) {
	set := s.areaSet(area)
	if set == nil {
		httpErr(w, http.StatusNotFound, "area has no vault notes")
		return
	}
	sources := s.areaSources(area)
	if len(sources) == 0 {
		httpErr(w, http.StatusBadRequest, "add material to this area first")
		return
	}
	created, rejected, failures, limited, err := s.runGeneration(r.Context(), set.ID, sources, area, s.areaGoal(area))
	if err != nil {
		if err == errNoMaterial {
			httpErr(w, http.StatusBadRequest, "add material to this area first")
		} else {
			httpErr(w, http.StatusServiceUnavailable, "DeepSeek could not generate cards; retry later")
		}
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"created": len(created), "cards": created,
		"rejected": rejected, "failed_passages": failures, "limited": limited, "cleared": cleared})
}

// areaSetIDs returns the store set IDs that hold an area's cards (its topic
// sets plus any legacy set named after the area).
func (s *Server) areaSetIDs(area string) []string {
	prefix := "01_Areas/" + area + "/"
	var ids []string
	seen := map[string]bool{}
	for _, set := range s.store.ListSets() {
		if strings.HasPrefix(set.VaultNote, prefix) || (set.VaultNote == "" && strings.EqualFold(set.Name, area)) {
			if !seen[set.ID] {
				ids = append(ids, set.ID)
				seen[set.ID] = true
			}
		}
	}
	return ids
}

// areaSet returns (or lazily creates) the canonical set that holds an area's cards.
func (s *Server) areaSet(area string) *store.Set {
	var topics []vaultTopic
	for _, t := range s.topics() {
		if t.Area == area {
			topics = append(topics, t)
		}
	}
	if len(topics) == 0 {
		return nil
	}
	// Prefer the combined note <Area>/concepts/<Area>.md; otherwise the first topic.
	var canonical *vaultTopic
	for i := range topics {
		if topics[i].Kind == "concepts" && topics[i].Title == area {
			canonical = &topics[i]
			break
		}
	}
	if canonical == nil {
		canonical = &topics[0]
	}
	return s.store.EnsureVaultSet(canonical.ID, area, canonical.Path)
}

// areaSources gathers every note in the area plus all resources linked to its sets.
func (s *Server) areaSources(area string) []*store.Source {
	sets := s.store.ListSets()
	byNote := map[string]string{}
	for _, set := range sets {
		if set.VaultNote != "" {
			byNote[set.VaultNote] = set.ID
		}
	}
	var out []*store.Source
	seen := map[string]bool{}
	for _, topic := range s.topics() {
		if topic.Area != area {
			continue
		}
		content, err := s.readTopic(topic.Path)
		if err != nil {
			continue
		}
		_, body := noteParts(content)
		if strings.TrimSpace(body) != "" {
			out = append(out, &store.Source{ID: "note:" + topic.Path, Title: topic.Title, Content: body})
		}
		if id := byNote[topic.Path]; id != "" {
			for _, src := range s.store.ListSources(id) {
				if seen[src.ID] {
					continue
				}
				seen[src.ID] = true
				out = append(out, src)
			}
		}
	}
	// Raw inbox notes are the user's unorganised ideas; include them as extra
	// direction so flashcard generation also mines the raw-*.md files.
	for _, rs := range s.rawSources() {
		out = append(out, rs)
	}
	return out
}

// rawSources reads the vault-root raw inbox (02_Resources/raw-*.md) into sources.
func (s *Server) rawSources() []*store.Source {
	dir := filepath.Join(s.vaultDir, "02_Resources")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []*store.Source
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "raw-") || !strings.HasSuffix(name, ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if len(data) > 512<<10 {
			data = data[:512<<10]
		}
		if strings.TrimSpace(string(data)) == "" {
			continue
		}
		out = append(out, &store.Source{ID: "note:raw:" + name, Title: name, Content: string(data)})
	}
	return out
}

// ensureAreaSet returns the set that owns an area's cards, creating a legacy
// set (no note) when the area has no vault topics yet.
func (s *Server) ensureAreaSet(area string) *store.Set {
	if set := s.areaSet(area); set != nil {
		return set
	}
	for _, set := range s.store.ListSets() {
		if set.VaultNote == "" && strings.EqualFold(set.Name, area) {
			return set
		}
	}
	return s.store.CreateSet(area)
}

// areaGoal returns the study goal recorded for an area, if any.
func (s *Server) areaGoal(area string) string {
	if set := s.areaSet(area); set != nil && set.Goal != "" {
		return set.Goal
	}
	for _, set := range s.store.ListSets() {
		if set.VaultNote == "" && strings.EqualFold(set.Name, area) && set.Goal != "" {
			return set.Goal
		}
	}
	return ""
}

// handleAreaGoal records the study goal for an area (e.g. "prepare me for a
// jury defence") so generation can frame answers around it.
func (s *Server) handleAreaGoal(w http.ResponseWriter, r *http.Request) {
	area := r.PathValue("area")
	set := s.ensureAreaSet(area)
	var req struct {
		Goal string `json:"goal"`
	}
	if err := decodeJSON(r, &req); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	s.store.SetGoal(set.ID, strings.TrimSpace(req.Goal))
	jsonResp(w, http.StatusOK, map[string]any{"goal": strings.TrimSpace(req.Goal)})
}

type areaSummary struct {
	Name   string `json:"name"`
	Topics int    `json:"topics"`
}

func (s *Server) listAreas() []areaSummary {
	byName := map[string]int{}
	for _, t := range s.topics() {
		byName[t.Area]++
	}
	for _, set := range s.store.ListSets() {
		if set.VaultNote == "" && strings.TrimSpace(set.Name) != "" {
			if _, ok := byName[set.Name]; !ok {
				byName[set.Name] = 0
			}
		}
	}
	out := make([]areaSummary, 0, len(byName))
	for name, n := range byName {
		out = append(out, areaSummary{Name: name, Topics: n})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (s *Server) handleAreas(w http.ResponseWriter, r *http.Request) {
	jsonResp(w, http.StatusOK, map[string]any{"areas": s.listAreas()})
}
