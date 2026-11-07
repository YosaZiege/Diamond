package adaptive

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestMasteryNewTopic(t *testing.T) {
	s := TopicStats{Topic: "go"}
	if got := s.Mastery(); !almostEqual(got, 0.5) {
		t.Fatalf("new topic mastery = %v, want 0.5", got)
	}
}

func TestMasteryAllCorrect(t *testing.T) {
	recent := []bool{true, true, true, true, true}
	s := TopicStats{Topic: "go", Attempts: 5, Correct: 5, Recent: recent}
	if got := s.Mastery(); !almostEqual(got, 1.0) {
		t.Fatalf("all-correct mastery = %v, want 1.0", got)
	}
}

func TestMasteryRecentWeighting(t *testing.T) {
	// 20 attempts, half correct overall, but the last 10 are all correct.
	// overall = 0.5, recent = 1.0 => 0.4*0.5 + 0.6*1.0 = 0.8
	recent := make([]bool, 10)
	for i := range recent {
		recent[i] = true
	}
	s := TopicStats{Topic: "go", Attempts: 20, Correct: 10, Recent: recent}
	if got := s.Mastery(); !almostEqual(got, 0.8) {
		t.Fatalf("blended mastery = %v, want 0.8", got)
	}
}

func TestMasteryNoRecentFallsBackToOverall(t *testing.T) {
	s := TopicStats{Topic: "go", Attempts: 4, Correct: 1}
	if got := s.Mastery(); !almostEqual(got, 0.25) {
		t.Fatalf("overall-only mastery = %v, want 0.25", got)
	}
}

func TestDifficultyBoundaries(t *testing.T) {
	truthy := func(n int) []bool {
		r := make([]bool, n)
		for i := range r {
			r[i] = true
		}
		return r
	}
	falsey := func(n int) []bool {
		return make([]bool, n)
	}

	tests := []struct {
		name       string
		stats      TopicStats
		mastery    float64
		difficulty Difficulty
	}{
		{"new topic", TopicStats{}, 0.5, Medium},
		// overall 0.25, recent 0 -> 0.4*0.25 = 0.1
		{"clearly easy", TopicStats{Attempts: 4, Correct: 1, Recent: falsey(4)}, 0.1, Easy},
		// overall 1.0, recent 0 -> 0.4*1.0 = 0.4 (exact easy/medium boundary -> medium)
		{"easy/medium boundary", TopicStats{Attempts: 100, Correct: 100, Recent: falsey(10)}, 0.4, Medium},
		// overall 0.375, recent 0.875 -> 0.15 + 0.525 = 0.675
		{"medium", TopicStats{Attempts: 8, Correct: 3, Recent: append(truthy(7), false)}, 0.675, Medium},
		// overall 0.375, recent 1.0 -> 0.15 + 0.6 = 0.75 (exact medium/hard boundary -> hard)
		{"medium/hard boundary", TopicStats{Attempts: 8, Correct: 3, Recent: truthy(8)}, 0.75, Hard},
		// all correct -> 1.0
		{"clearly hard", TopicStats{Attempts: 5, Correct: 5, Recent: truthy(5)}, 1.0, Hard},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.stats.Mastery(); !almostEqual(got, tc.mastery) {
				t.Fatalf("Mastery() = %v, want %v", got, tc.mastery)
			}
			if got := tc.stats.Difficulty(); got != tc.difficulty {
				t.Fatalf("Difficulty() = %q, want %q", got, tc.difficulty)
			}
		})
	}
}

func TestRecordIncrementsAndPersists(t *testing.T) {
	dir := t.TempDir()
	eng, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	eng.Record("go", true)
	eng.Record("go", true)
	eng.Record("go", false)

	s := eng.GetStats("go")
	if s.Attempts != 3 {
		t.Fatalf("Attempts = %d, want 3", s.Attempts)
	}
	if s.Correct != 2 {
		t.Fatalf("Correct = %d, want 2", s.Correct)
	}

	// Reload from disk — persistence must survive a fresh Engine.
	reloaded, err := New(dir)
	if err != nil {
		t.Fatalf("New (reload): %v", err)
	}
	rs := reloaded.GetStats("go")
	if rs.Attempts != 3 || rs.Correct != 2 {
		t.Fatalf("reloaded stats = %+v, want attempts=3 correct=2", rs)
	}
}

func TestRecordRecentCappedAtTen(t *testing.T) {
	eng, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// First two wrong (will be dropped once we exceed 10), then ten right.
	eng.Record("go", false)
	eng.Record("go", false)
	for i := 0; i < 10; i++ {
		eng.Record("go", true)
	}

	s := eng.GetStats("go")
	if len(s.Recent) != 10 {
		t.Fatalf("len(Recent) = %d, want 10 (cap)", len(s.Recent))
	}
	for _, v := range s.Recent {
		if !v {
			t.Fatalf("Recent should hold only the last 10 (all correct), got %v", s.Recent)
		}
	}
	if s.Attempts != 12 || s.Correct != 10 {
		t.Fatalf("Attempts/Correct = %d/%d, want 12/10", s.Attempts, s.Correct)
	}
}

func TestWeakAreasSortedAndCapped(t *testing.T) {
	eng, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Build clearly ordered mastery: "weak" mostly wrong, "ok" mixed, "strong" all right.
	eng.Record("weak", false)
	eng.Record("weak", false)
	eng.Record("ok", true)
	eng.Record("ok", false)
	eng.Record("strong", true)
	eng.Record("strong", true)

	weak := eng.WeakAreas(5)
	if len(weak) != 3 {
		t.Fatalf("WeakAreas(5) len = %d, want 3", len(weak))
	}
	if weak[0].Topic != "weak" {
		t.Fatalf("first weak area = %q, want %q", weak[0].Topic, "weak")
	}
	if weak[2].Topic != "strong" {
		t.Fatalf("last weak area = %q, want %q", weak[2].Topic, "strong")
	}
	for i := 1; i < len(weak); i++ {
		if weak[i-1].Mastery() > weak[i].Mastery() {
			t.Fatalf("weak areas not sorted ascending: %v", weak)
		}
	}
}
