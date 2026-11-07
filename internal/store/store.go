// Package store provides a local, human-readable JSON persistence layer for the
// Diamond study app. No external database: everything lives in a single file
// under DIAMOND_DATA_DIR so you can inspect, back up, or even hand-edit it.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Set is a study set: a named container for sources, notes, and cards.
type Set struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	VaultNote string    `json:"vault_note,omitempty"`
	Goal      string    `json:"goal,omitempty"`
}

// Source is imported study material (pasted text, uploaded file, or URL).
type Source struct {
	ID           string    `json:"id"`
	SetID        string    `json:"set_id"`
	Kind         string    `json:"kind"` // text | markdown | pdf | url
	Title        string    `json:"title"`
	CreatedAt    time.Time `json:"created_at"`
	NextRune     int       `json:"next_rune,omitempty"`
	ResourcePath string    `json:"resource_path,omitempty"`
	// Content is kept out of the main JSON file and stored in its own file under
	// <dataDir>/sources/<id>.txt, so large documents never slow down card/note writes.
	Content string `json:"-"`
}

// Note is a generated or authored note attached to a study set.
type Note struct {
	ID        string    `json:"id"`
	SetID     string    `json:"set_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// Card is a flashcard with spaced-repetition state (SM-2).
type Card struct {
	ID         string     `json:"id"`
	SetID      string     `json:"set_id"`
	Front      string     `json:"front"`
	Back       string     `json:"back"`
	Tags       []string   `json:"tags"`
	Ease       float64    `json:"ease"`
	Interval   int        `json:"interval_days"`
	Reps       int        `json:"reps"`
	Lapses     int        `json:"lapses"`
	DueAt      time.Time  `json:"due_at"`
	CreatedAt  time.Time  `json:"created_at"`
	Reviewed   *time.Time `json:"reviewed_at,omitempty"`
	SourceID   string     `json:"source_id,omitempty"`
	Evidence   string     `json:"evidence,omitempty"`
	Feedback   string     `json:"feedback,omitempty"`
	Area       string     `json:"area,omitempty"`
	AnkiFile   string     `json:"anki_file,omitempty"` // relative to the vault root
	AnkiID     string     `json:"anki_id,omitempty"`
	AnkiFront  string     `json:"anki_front,omitempty"`
	SyncNeeded bool       `json:"sync_needed,omitempty"`
}

type fileData struct {
	Sets    map[string]*Set    `json:"sets"`
	Sources map[string]*Source `json:"sources"`
	Notes   map[string]*Note   `json:"notes"`
	Cards   map[string]*Card   `json:"cards"`
}

// Store is a concurrency-safe JSON-backed store.
type Store struct {
	mu     sync.RWMutex
	path   string
	srcDir string
	data   fileData
}

// New opens (or creates) the store file at dir/diamond-store.json.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	srcDir := filepath.Join(dir, "sources")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		path:   filepath.Join(dir, "diamond-store.json"),
		srcDir: srcDir,
		data: fileData{
			Sets:    make(map[string]*Set),
			Sources: make(map[string]*Source),
			Notes:   make(map[string]*Note),
			Cards:   make(map[string]*Card),
		},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) srcFile(id string) string {
	return filepath.Join(s.srcDir, id+".txt")
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(raw) == 0 {
		return nil
	}

	// Detect legacy inline source content (pre-split format) so we can migrate it.
	var legacy struct {
		Sources map[string]struct {
			Content string `json:"content"`
		} `json:"sources"`
	}
	_ = json.Unmarshal(raw, &legacy)

	if err := json.Unmarshal(raw, &s.data); err != nil {
		return err
	}

	// Load source content from per-source files, migrating legacy inline content.
	for id, src := range s.data.Sources {
		cf := s.srcFile(id)
		if b, err := os.ReadFile(cf); err == nil {
			src.Content = string(b)
		} else if lc, ok := legacy.Sources[id]; ok && lc.Content != "" {
			src.Content = lc.Content
			_ = os.WriteFile(cf, []byte(lc.Content), 0o644)
		}
	}
	return nil
}

func (s *Store) save() error {
	// Persist metadata only: source content lives in separate files and is
	// written once on AddSource, so card/note writes stay fast regardless of
	// how large the imported documents are.
	type srcOut struct {
		ID           string    `json:"id"`
		SetID        string    `json:"set_id"`
		Kind         string    `json:"kind"`
		Title        string    `json:"title"`
		CreatedAt    time.Time `json:"created_at"`
		NextRune     int       `json:"next_rune,omitempty"`
		ResourcePath string    `json:"resource_path,omitempty"`
	}
	out := struct {
		Sets    map[string]*Set   `json:"sets"`
		Sources map[string]srcOut `json:"sources"`
		Notes   map[string]*Note  `json:"notes"`
		Cards   map[string]*Card  `json:"cards"`
	}{
		Sets:    s.data.Sets,
		Notes:   s.data.Notes,
		Cards:   s.data.Cards,
		Sources: make(map[string]srcOut, len(s.data.Sources)),
	}
	for id, src := range s.data.Sources {
		out.Sources[id] = srcOut{ID: src.ID, SetID: src.SetID, Kind: src.Kind, Title: src.Title, CreatedAt: src.CreatedAt, NextRune: src.NextRune, ResourcePath: src.ResourcePath}
	}

	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// ---- Sets ----

func (s *Store) CreateSet(name string) *Set {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := &Set{ID: newID(), Name: name, CreatedAt: time.Now()}
	s.data.Sets[st.ID] = st
	_ = s.save()
	return st
}

// EnsureVaultSet creates a backing study record only when a vault note is opened.
// The note itself is never copied to the store.
func (s *Store) EnsureVaultSet(id, name, relativeNote string) *Set {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.data.Sets {
		if existing.VaultNote == relativeNote {
			return existing
		}
	}
	if existing, ok := s.data.Sets[id]; ok {
		return existing
	}
	set := &Set{ID: id, Name: name, VaultNote: relativeNote, CreatedAt: time.Now()}
	s.data.Sets[id] = set
	_ = s.save()
	return set
}

// BindLegacySet attaches an old set to an existing vault topic without moving
// or dropping its cards. A new topic record must be empty before it is replaced.
func (s *Store) BindLegacySet(oldID, topicID, relativeNote string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.data.Sets[oldID]
	if !ok || old.VaultNote != "" {
		return false
	}
	for _, set := range s.data.Sets {
		if set.VaultNote == relativeNote && set.ID != topicID {
			return false
		}
	}
	if _, ok := s.data.Sets[topicID]; ok {
		for _, c := range s.data.Cards {
			if c.SetID == topicID {
				return false
			}
		}
		for _, src := range s.data.Sources {
			if src.SetID == topicID {
				return false
			}
		}
		for _, n := range s.data.Notes {
			if n.SetID == topicID {
				return false
			}
		}
		delete(s.data.Sets, topicID)
	}
	old.VaultNote = relativeNote
	_ = s.save()
	return true
}

func (s *Store) GetSet(id string) (*Set, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.data.Sets[id]
	return st, ok
}

func (s *Store) RenameSet(id, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.data.Sets[id]
	if !ok {
		return false
	}
	st.Name = name
	_ = s.save()
	return true
}

// SetGoal records the study goal for a set (area), e.g. "prepare for a jury defence".
func (s *Store) SetGoal(id, goal string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.data.Sets[id]
	if !ok {
		return false
	}
	st.Goal = goal
	_ = s.save()
	return true
}

func (s *Store) ListSets() []*Set {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Set, 0, len(s.data.Sets))
	for _, st := range s.data.Sets {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Store) DeleteSet(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Sets, id)
	for k, src := range s.data.Sources {
		if src.SetID == id {
			_ = os.Remove(s.srcFile(k))
			delete(s.data.Sources, k)
		}
	}
	for k, n := range s.data.Notes {
		if n.SetID == id {
			delete(s.data.Notes, k)
		}
	}
	for k, c := range s.data.Cards {
		if c.SetID == id {
			delete(s.data.Cards, k)
		}
	}
	_ = s.save()
}

// ---- Sources ----

func (s *Store) AddSource(setID, kind, title, content string) *Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := &Source{
		ID:        newID(),
		SetID:     setID,
		Kind:      kind,
		Title:     title,
		Content:   content,
		CreatedAt: time.Now(),
	}
	s.data.Sources[src.ID] = src
	// Content is written once to its own file; save() only persists metadata.
	_ = os.WriteFile(s.srcFile(src.ID), []byte(content), 0o644)
	_ = s.save()
	return src
}

func (s *Store) ListSources(setID string) []*Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Source, 0)
	for _, src := range s.data.Sources {
		if src.SetID == setID {
			out = append(out, src)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Store) GetSource(id string) (*Source, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src, ok := s.data.Sources[id]
	return src, ok
}

func (s *Store) LinkSourceResource(id, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.data.Sources[id]
	if !ok {
		return false
	}
	src.ResourcePath = path
	_ = s.save()
	return true
}

func (s *Store) AdvanceSource(id string, next int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if src, ok := s.data.Sources[id]; ok && next > src.NextRune {
		src.NextRune = next
		_ = s.save()
	}
}

func (s *Store) DeleteSource(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Sources, id)
	_ = os.Remove(s.srcFile(id))
	_ = s.save()
}

// CombinedText returns the concatenated content of all sources in a set, for
// grounding LLM generation on the whole study set.
func (s *Store) CombinedText(setID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var b []byte
	for _, src := range s.data.Sources {
		if src.SetID == setID {
			b = append(b, []byte("### "+src.Title+"\n"+src.Content+"\n\n")...)
		}
	}
	return string(b)
}

// ---- Notes ----

func (s *Store) AddNote(setID, title, body string) *Note {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := &Note{ID: newID(), SetID: setID, Title: title, Body: body, CreatedAt: time.Now()}
	s.data.Notes[n.ID] = n
	_ = s.save()
	return n
}

func (s *Store) ListNotes(setID string) []*Note {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Note, 0)
	for _, n := range s.data.Notes {
		if n.SetID == setID {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Store) GetNote(id string) (*Note, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.data.Notes[id]
	return n, ok
}

func (s *Store) UpdateNote(id, title, body string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.data.Notes[id]
	if !ok {
		return false
	}
	n.Title = title
	n.Body = body
	_ = s.save()
	return true
}

func (s *Store) DeleteNote(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Notes, id)
	_ = s.save()
}

// ---- Cards ----

func (s *Store) AddCard(setID, front, back string, tags []string) *Card {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tags == nil {
		tags = []string{}
	}
	c := &Card{
		ID:        newID(),
		SetID:     setID,
		Front:     front,
		Back:      back,
		Tags:      tags,
		Ease:      2.5,
		Interval:  0,
		Reps:      0,
		Lapses:    0,
		DueAt:     time.Now(),
		CreatedAt: time.Now(),
	}
	s.data.Cards[c.ID] = c
	_ = s.save()
	return c
}

// AddGroundedCards persists a generated batch in a single metadata write.
func (s *Store) AddGroundedCards(setID string, cards []Card) []*Card {
	s.mu.Lock()
	defer s.mu.Unlock()
	created := make([]*Card, 0, len(cards))
	for _, card := range cards {
		card.ID = newID()
		card.SetID = setID
		card.Ease = 2.5
		card.DueAt = time.Now()
		card.CreatedAt = card.DueAt
		if card.Tags == nil {
			card.Tags = []string{}
		}
		c := card
		s.data.Cards[c.ID] = &c
		created = append(created, &c)
	}
	if len(created) > 0 {
		_ = s.save()
	}
	return created
}

// LinkCard records the vault location after an import or successful Anki write.
func (s *Store) LinkCard(id, path, ankiID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.data.Cards[id]
	if !ok {
		return false
	}
	c.AnkiFile, c.AnkiID, c.SyncNeeded = path, ankiID, false
	c.AnkiFront = c.Front
	_ = s.save()
	return true
}

func (s *Store) SetCardFeedback(id, feedback string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.data.Cards[id]
	if !ok {
		return false
	}
	c.Feedback = feedback
	_ = s.save()
	return true
}

func (s *Store) ReviseCard(id, front, back, evidence string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.data.Cards[id]
	if !ok {
		return false
	}
	c.Front, c.Back, c.Evidence, c.Feedback = front, back, evidence, ""
	if c.AnkiFile != "" {
		c.SyncNeeded = true
	}
	_ = s.save()
	return true
}

func (s *Store) ListCards(setID string) []*Card {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Card, 0)
	for _, c := range s.data.Cards {
		if c.SetID == setID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *Store) GetCard(id string) (*Card, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.data.Cards[id]
	return c, ok
}

func (s *Store) UpdateCard(id, front, back string, tags []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.data.Cards[id]
	if !ok {
		return false
	}
	c.Front = front
	c.Back = back
	c.Tags = tags
	if c.AnkiFile != "" {
		c.SyncNeeded = true
	}
	c.Feedback = ""
	_ = s.save()
	return true
}

func (s *Store) DeleteCard(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Cards, id)
	_ = s.save()
}

// ClearGeneratedCards removes Diamond-generated cards (not yet linked to Anki)
// from a set, returning how many were removed. Anki-linked cards are kept.
func (s *Store) ClearGeneratedCards(setID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, c := range s.data.Cards {
		if c.SetID == setID && c.AnkiFile == "" {
			delete(s.data.Cards, id)
			n++
		}
	}
	if n > 0 {
		_ = s.save()
	}
	return n
}

// DueCards returns cards in a set whose due date has passed, soonest first.
func (s *Store) DueCards(setID string) []*Card {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	out := make([]*Card, 0)
	for _, c := range s.data.Cards {
		if c.SetID == setID && !c.DueAt.After(now) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DueAt.Before(out[j].DueAt) })
	return out
}

// Review applies an SM-2 grade (0..5) to a card and returns the updated card.
// Grades: 0 = forgot, 3 = hard, 4 = good, 5 = easy.
func (s *Store) Review(id string, grade int) (*Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.data.Cards[id]
	if !ok {
		return nil, fmt.Errorf("card not found")
	}
	applySM2(c, grade)
	_ = s.save()
	return c, nil
}

func clampEase(e float64) float64 {
	if e < 1.3 {
		return 1.3
	}
	if e > 3.0 {
		return 3.0
	}
	return e
}

func applySM2(c *Card, grade int) {
	now := time.Now()
	c.Reviewed = &now

	if grade < 3 {
		c.Lapses++
		c.Reps = 0
		c.Interval = 0
		c.Ease = clampEase(c.Ease - 0.2)
		c.DueAt = now.Add(1 * time.Minute)
		return
	}

	switch c.Reps {
	case 0:
		c.Interval = 1
	case 1:
		c.Interval = 6
	default:
		c.Interval = int(math.Round(float64(c.Interval) * c.Ease))
	}
	c.Reps++

	switch grade {
	case 3:
		c.Ease = clampEase(c.Ease - 0.15)
	case 5:
		c.Ease = clampEase(c.Ease + 0.1)
	}
	c.DueAt = now.AddDate(0, 0, c.Interval)
}

// Stats summarizes a set for the dashboard.
type Stats struct {
	Total   int `json:"total"`
	Due     int `json:"due"`
	New     int `json:"new"`
	Learned int `json:"learned"`
}

func (s *Store) SetStats(setID string) Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	var st Stats
	for _, c := range s.data.Cards {
		if c.SetID != setID {
			continue
		}
		st.Total++
		if !c.DueAt.After(now) {
			st.Due++
		}
		if c.Reps == 0 {
			st.New++
		} else {
			st.Learned++
		}
	}
	return st
}
