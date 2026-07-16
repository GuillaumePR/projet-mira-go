package enrichment

import (
	"math"
	"testing"
)

func TestExtractTags_DeterministicAndFiltered(t *testing.T) {
	text := "Le chat mange le poisson. Le chat dort. Le chat joue avec le poisson."
	tags := ExtractTags(text, 3)

	if len(tags) != 3 {
		t.Fatalf("expected 3 tags, got %d: %v", len(tags), tags)
	}
	// "chat" (x3) et "poisson" (x2) doivent dominer ; les mots vides
	// ("le") et courts ne doivent jamais apparaître.
	if tags[0] != "chat" {
		t.Errorf("expected top tag %q, got %q", "chat", tags[0])
	}
	for _, forbidden := range []string{"le", "et", "la"} {
		for _, tag := range tags {
			if tag == forbidden {
				t.Errorf("stop word %q leaked into tags: %v", forbidden, tags)
			}
		}
	}
}

func TestExtractTags_Deterministic_RepeatedCalls(t *testing.T) {
	text := "Kubernetes deployment scaling automation monitoring logging"
	a := ExtractTags(text, 5)
	b := ExtractTags(text, 5)
	if len(a) != len(b) {
		t.Fatalf("non-deterministic tag count: %v vs %v", a, b)
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("non-deterministic tags: %v vs %v", a, b)
		}
	}
}

func TestSummarize_ShortContentUnchanged(t *testing.T) {
	content := "Contenu court."
	if got := Summarize(content, 160); got != content {
		t.Errorf("expected unchanged content, got %q", got)
	}
}

func TestSummarize_TruncatesAtWordBoundary(t *testing.T) {
	content := "Ceci est un contenu volontairement plus long que la limite autorisée pour vérifier la troncature au mot le plus proche."
	summary := Summarize(content, 40)

	if len([]rune(summary)) > 41 { // 40 + "…"
		t.Errorf("summary too long: %d runes: %q", len([]rune(summary)), summary)
	}
	if summary[len(summary)-1] == ' ' {
		t.Errorf("summary should not end with a space before ellipsis: %q", summary)
	}
}

func TestScore_WithinBounds(t *testing.T) {
	cases := []struct {
		title   string
		content string
	}{
		{"", ""},
		{"Titre", "Contenu bref."},
		{"Titre long", stringsRepeat("mot ", 200)},
	}
	for _, c := range cases {
		score := Score(c.title, c.content)
		if score < 0 || score > 1 {
			t.Errorf("score out of bounds [0,1]: %f for content len %d", score, len(c.content))
		}
	}
}

func TestScore_LongerRicherContentScoresHigher(t *testing.T) {
	short := Score("Note", "Un mot.")
	long := Score("Note", stringsRepeat("mot varié ", 100))
	if long <= short {
		t.Errorf("expected longer/richer content to score higher: short=%f long=%f", short, long)
	}
}

func TestEmbedding_DeterministicAndNormalized(t *testing.T) {
	text := "Contenu de test pour embedding"
	v1 := Embedding(text, 16)
	v2 := Embedding(text, 16)

	if len(v1) != 16 {
		t.Fatalf("expected 16 dims, got %d", len(v1))
	}
	for i := range v1 {
		if v1[i] != v2[i] {
			t.Fatalf("embedding is not deterministic at dim %d: %f vs %f", i, v1[i], v2[i])
		}
	}

	var normSq float64
	for _, x := range v1 {
		normSq += float64(x) * float64(x)
	}
	norm := math.Sqrt(normSq)
	if math.Abs(norm-1.0) > 1e-6 {
		t.Errorf("expected unit-normalized embedding, got norm=%f", norm)
	}
}

func TestEmbedding_DifferentTextsDiffer(t *testing.T) {
	a := Embedding("premier texte", 16)
	b := Embedding("second texte totalement différent", 16)

	same := true
	for i := range a {
		if a[i] != b[i] {
			same = false
			break
		}
	}
	if same {
		t.Error("expected different texts to produce different embeddings")
	}
}

func stringsRepeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}
