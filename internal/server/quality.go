package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/yosa/diamond/internal/store"
)

// The number of cards is deliberately chosen by the model from supported facts.
// Limits bound API cost; a response reports how much material was covered.
const maxSourceRunes = 24000
const maxGenerationChunks = 16

const cardRubric = `You are a flashcard author. The passage below shows what the learner is studying — treat it as DIRECTION, not the only source of truth. Use your own knowledge to write accurate, useful flashcards on that topic; you may correct or go beyond the passage.
Generate cards that are accurate and clearly relevant to the topic. Zero is acceptable if the passage gives no useful direction.
Prefer questions that test understanding and application over rote recall.
Answer each question fully and correctly — don't truncate, and don't split into one-concept cards unless the question itself is narrow. Skip diagrams and filler, not substance.
Use the SAME LANGUAGE as the passage.
If an "Area goal" is provided, write every card so it directly serves that goal.
If an answer is directly supported by the passage, you may quote it in "evidence"; otherwise set "evidence" to "". Never fabricate a quote.
Return ONLY JSON: {"cards":[{"front":"...","back":"...","evidence":"optional quote or empty","tags":["topic"]}]}`

type cardCandidate struct {
	Front    string   `json:"front"`
	Back     string   `json:"back"`
	Evidence string   `json:"evidence"`
	Tags     []string `json:"tags"`
}

func cleanText(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

func supported(candidate cardCandidate, passage string) bool {
	return len([]rune(strings.TrimSpace(candidate.Front))) >= 8 && strings.TrimSpace(candidate.Back) != ""
}

// Read only the next window of a large source; repeated generation continues
// where the last pass stopped rather than forever sampling the first page.
func passageChunks(s string, offset int) ([]string, bool) {
	var runes []rune
	clipped := false
	pos := 0
	for _, r := range s {
		if pos >= offset {
			if len(runes) == maxSourceRunes {
				clipped = true
				break
			}
			runes = append(runes, r)
		}
		pos++
	}
	var chunks []string
	for len(runes) > 0 {
		n := len(runes)
		if n > 4000 {
			n = 4000
		}
		chunks = append(chunks, string(runes[:n]))
		runes = runes[n:]
	}
	return chunks, clipped
}

func (s *Server) generateQualityCards(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetID    string `json:"set_id"`
		SourceID string `json:"source_id"`
		Count    int    `json:"count"` // accepted for old clients; intentionally ignored
	}
	if err := decodeJSON(r, &req); err != nil || req.SetID == "" {
		httpErr(w, http.StatusBadRequest, "set_id required")
		return
	}
	set, ok := s.store.GetSet(req.SetID)
	if !ok {
		httpErr(w, http.StatusNotFound, "set not found")
		return
	}
	area := areaOf(set)
	goal := s.areaGoal(area)
	sources := s.store.ListSources(req.SetID)
	if set.VaultNote != "" {
		content, err := s.readTopic(set.VaultNote)
		if err != nil {
			httpErr(w, http.StatusNotFound, "vault note unavailable")
			return
		}
		_, body := noteParts(content)
		if strings.TrimSpace(body) != "" {
			sources = append([]*store.Source{{ID: "note:vault", SetID: req.SetID, Title: set.Name, Content: body}}, sources...)
		}
	}
	if req.SourceID != "" {
		var selected *store.Source
		for _, src := range sources {
			if src.ID == req.SourceID {
				selected = src
				break
			}
		}
		sources = nil
		if selected != nil {
			sources = []*store.Source{selected}
		}
	}

	created, rejected, failures, limited, err := s.runGeneration(r.Context(), req.SetID, sources, area, goal)
	if err != nil {
		if err == errNoMaterial {
			httpErr(w, http.StatusBadRequest, "add material or a new source; all current passages have been studied")
		} else {
			httpErr(w, http.StatusServiceUnavailable, "DeepSeek could not generate cards; retry later")
		}
		return
	}
	jsonResp(w, http.StatusOK, map[string]any{"created": len(created), "cards": created,
		"rejected": rejected, "failed_passages": failures, "limited": limited})
}

var errNoMaterial = fmt.Errorf("no material")
var errAllFailed = fmt.Errorf("all passages failed")

// runGeneration chunks the given sources, generates grounded cards in parallel,
// deduplicates against existing cards, and persists them under setID. Cards are
// tagged with the area so flashcards stay area-scoped rather than concept-scoped.
func (s *Server) runGeneration(ctx context.Context, setID string, sources []*store.Source, area, goal string) (created []*store.Card, rejected, failures int, limited bool, err error) {
	type job struct {
		sourceID, passage string
		endRune           int
	}
	var jobs []job
	type sourcePassages struct {
		id     string
		chunks []string
		offset int
	}
	var grouped []sourcePassages
	for _, src := range sources {
		chunks, clipped := passageChunks(src.Content, src.NextRune)
		limited = limited || clipped
		grouped = append(grouped, sourcePassages{src.ID, chunks, src.NextRune})
	}
	// Give every document a chance before taking a second passage from any one.
	for n := 0; ; n++ {
		found := false
		for _, src := range grouped {
			if n >= len(src.chunks) {
				continue
			}
			found = true
			if len(jobs) == maxGenerationChunks {
				limited = true
				continue
			}
			jobs = append(jobs, job{src.id, src.chunks[n], src.offset + n*4000 + len([]rune(src.chunks[n]))})
		}
		if !found {
			break
		}
	}
	if len(jobs) == 0 {
		return nil, 0, 0, limited, errNoMaterial
	}

	type result struct {
		sourceID, passage string
		endRune           int
		cards             []cardCandidate
		err               error
	}
	sem := make(chan struct{}, 3)
	results := make([]result, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func(i int, j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			user := "Passage:\n" + j.passage
			if goal != "" {
				user = "Area goal (frame every card to serve this):\n" + goal + "\n\n" + user
			}
			answer, err := s.llm.Chat(ctx, cardRubric, user)
			results[i] = result{sourceID: j.sourceID, passage: j.passage, endRune: j.endRune, err: err}
			if err == nil {
				var parsed struct {
					Cards []cardCandidate `json:"cards"`
				}
				if err = parseJSON(answer, &parsed); err == nil {
					results[i].cards = parsed.Cards
				} else {
					results[i].err = err
				}
			}
		}(i, j)
	}
	wg.Wait()

	seen := make(map[string]bool)
	for _, c := range s.store.ListCards(setID) {
		seen[cleanText(c.Front)] = true
	}
	var accepted []store.Card
	advances := make(map[string]int)
	blocked := make(map[string]bool)
	for _, res := range results {
		if res.err != nil {
			failures++
			blocked[res.sourceID] = true
			continue
		}
		if !blocked[res.sourceID] && res.endRune > advances[res.sourceID] {
			advances[res.sourceID] = res.endRune
		}
		for _, c := range res.cards {
			key := cleanText(c.Front)
			if !supported(c, res.passage) || seen[key] {
				rejected++
				continue
			}
			seen[key] = true
			tags := c.Tags
			if area != "" {
				tags = appendTag(tags, "#"+strings.ToLower(strings.ReplaceAll(area, " ", "-")))
			}
			accepted = append(accepted, store.Card{Front: strings.TrimSpace(c.Front), Back: strings.TrimSpace(c.Back),
				Evidence: strings.TrimSpace(c.Evidence), SourceID: res.sourceID, Tags: tags, Area: area})
		}
	}
	if failures == len(jobs) {
		return nil, 0, failures, limited, errAllFailed
	}
	created = s.store.AddGroundedCards(setID, accepted)
	for id, offset := range advances {
		if strings.HasPrefix(id, "note:") {
			continue
		}
		s.store.AdvanceSource(id, offset)
	}
	return created, rejected, failures, limited, nil
}

func appendTag(tags []string, tag string) []string {
	for _, t := range tags {
		if strings.EqualFold(t, tag) {
			return tags
		}
	}
	return append(tags, tag)
}

// areaOf returns the vault area a set belongs to, derived from its note path.
func areaOf(set *store.Set) string {
	if set.VaultNote == "" {
		return ""
	}
	parts := strings.Split(set.VaultNote, "/")
	if len(parts) >= 2 {
		return parts[1]
	}
	return ""
}

func (s *Server) handleCardFeedback(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, ok := s.store.GetCard(id)
	if !ok {
		httpErr(w, http.StatusNotFound, "card not found")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Reason) == "" {
		httpErr(w, http.StatusBadRequest, "reason required")
		return
	}
	s.store.SetCardFeedback(id, strings.TrimSpace(req.Reason))
	jsonResp(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCardRevise(w http.ResponseWriter, r *http.Request) {
	c, ok := s.store.GetCard(r.PathValue("id"))
	if !ok {
		httpErr(w, http.StatusNotFound, "card not found")
		return
	}
	if strings.TrimSpace(c.Feedback) == "" {
		httpErr(w, http.StatusBadRequest, "flag the problem first")
		return
	}
	context := c.Evidence
	if src, ok := s.store.GetSource(c.SourceID); ok && src.SetID == c.SetID {
		if at := strings.Index(src.Content, c.Evidence); c.Evidence != "" && at >= 0 {
			start := at - 1000
			if start < 0 {
				start = 0
			}
			end := at + len(c.Evidence) + 2000
			if end > len(src.Content) {
				end = len(src.Content)
			}
			context = strings.ToValidUTF8(src.Content[start:end], "")
		} else {
			context = truncate(src.Content, 4000)
		}
	} else if context == "" {
		// Imported Anki cards have no original document; treat their existing
		// answer as the claim to improve and require the revision to cite it.
		context = c.Front + "\n" + c.Back
	}
	prompt := fmt.Sprintf("Study context (direction only, not the source of truth):\n%s\n\nCurrent card:\nQ: %s\nA: %s\n\nLearner feedback: %s\n\nRevise or discard if it cannot be made useful. Respect the question: answer exactly what the front asks, fully — use your own knowledge where the notes are incomplete. Avoid diagrams and filler, not substance. Return ONLY JSON: {\"front\":\"...\",\"back\":\"...\",\"evidence\":\"optional short quote from the notes, or empty\"}. For discard, return empty front.", context, c.Front, c.Back, c.Feedback)
	answer, err := s.llm.Chat(r.Context(), "You are a flashcard editor. Match the source language. Use your own knowledge freely; the learner's notes are direction, not the only source of truth. Answer exactly what the card asks, fully and clearly — don't truncate, and don't split into separate one-fact cards. Fix the learner's specific complaint.", prompt)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, "DeepSeek unavailable")
		return
	}
	var revised cardCandidate
	if err := parseJSON(answer, &revised); err != nil {
		httpErr(w, http.StatusBadGateway, "invalid revision from model")
		return
	}
	if !supported(revised, context) {
		httpErr(w, http.StatusUnprocessableEntity, "could not produce a usable revision; edit the card manually")
		return
	}
	if !s.store.ReviseCard(c.ID, revised.Front, revised.Back, revised.Evidence) {
		httpErr(w, http.StatusNotFound, "card not found")
		return
	}
	jsonResp(w, http.StatusOK, s.storeCard(c.ID))
}

func (s *Server) storeCard(id string) *store.Card { c, _ := s.store.GetCard(id); return c }
