package server

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/yosa/diamond/internal/store"
)

var questionNumber = regexp.MustCompile(`^[\d]+[\.\)\:]?\s+`)

// answerRubric turns a learner's question into the answer side of a flashcard,
// using general knowledge — the topic area is only direction.
const answerRubric = `You write the answer side of a study flashcard. The question belongs to the given topic area. Answer it fully and accurately using your own knowledge. Be clear and complete, not padded. No diagrams; use a short paragraph or a few bullets. If an area goal is given, frame the answer to serve that goal. Reply with ONLY the answer text — no preamble, no "Answer:".`

// splitQuestions turns a pasted block (numbered list, bullets, or bare lines,
// with optional "# Section" headers) into individual questions.
func splitQuestions(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = questionNumber.ReplaceAllString(line, "")
		line = strings.TrimLeft(line, "-*\u2022•")
		line = strings.TrimSpace(line)
		if line == "" || len([]rune(line)) < 8 {
			continue
		}
		out = append(out, line)
	}
	return out
}

// handleQuestions accepts free-form questions with no concept note and turns
// each into an area-scoped flashcard (front = question, back = model answer).
func (s *Server) handleQuestions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Area string `json:"area"`
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Area) == "" || strings.TrimSpace(req.Text) == "" {
		httpErr(w, http.StatusBadRequest, "area and text required")
		return
	}
	area := strings.TrimSpace(req.Area)
	set := s.ensureAreaSet(area)
	questions := splitQuestions(req.Text)
	if len(questions) == 0 {
		httpErr(w, http.StatusBadRequest, "could not find any questions in the text")
		return
	}
	if len(questions) > 50 {
		questions = questions[:50]
	}
	created, failures := s.generateAnswers(r.Context(), set.ID, area, s.areaGoal(area), questions)
	jsonResp(w, http.StatusOK, map[string]any{"created": len(created), "cards": created, "failed": failures})
}

func (s *Server) generateAnswers(ctx context.Context, setID, area, goal string, questions []string) ([]*store.Card, int) {
	tag := "#" + strings.ToLower(strings.ReplaceAll(area, " ", "-"))
	cards := make([]*store.Card, len(questions))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures int
	for i, q := range questions {
		wg.Add(1)
		go func(i int, q string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			user := "Topic area: " + area
			if goal != "" {
				user += "\nArea goal: " + goal
			}
			user += "\n\nQuestion:\n" + q
			answer, err := s.llm.Chat(ctx, answerRubric, user)
			if err != nil {
				mu.Lock()
				failures++
				mu.Unlock()
				return
			}
			cards[i] = &store.Card{Front: q, Back: strings.TrimSpace(answer), Area: area, Tags: []string{tag}}
		}(i, q)
	}
	wg.Wait()

	seen := make(map[string]bool)
	for _, c := range s.store.ListCards(setID) {
		seen[cleanText(c.Front)] = true
	}
	var accepted []store.Card
	for _, c := range cards {
		if c == nil || strings.TrimSpace(c.Back) == "" || seen[cleanText(c.Front)] {
			continue
		}
		seen[cleanText(c.Front)] = true
		accepted = append(accepted, *c)
	}
	created := s.store.AddGroundedCards(setID, accepted)
	return created, failures
}
