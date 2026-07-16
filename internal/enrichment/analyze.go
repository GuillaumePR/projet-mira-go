// Package enrichment implémente le pipeline d'enrichissement asynchrone
// des notes : extraction de tags, résumé court, score et embedding.
//
// Il n'y a pas d'appel à un vrai modèle de langage ici : les fonctions
// de ce fichier sont des heuristiques simples et déterministes ("mock"),
// suffisantes pour ce TP et pour illustrer le pipeline asynchrone sans
// dépendre d'un service externe (ni clé API, ni accès réseau). Le
// Analyzer est isolé derrière une interface pour pouvoir être remplacé
// par un vrai client LLM/embeddings sans toucher au reste du pipeline.
package enrichment

import (
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"unicode"

	"notes-api/internal/core"
)

// Analyzer calcule les enrichissements d'une note à partir de son
// titre et de son contenu. MockAnalyzer est l'implémentation par
// défaut ; toute autre implémentation (appel à un vrai modèle) doit
// satisfaire la même interface.
type Analyzer interface {
	Analyze(title, content string) core.EnrichmentResult
}

// MockAnalyzer est l'implémentation déterministe utilisée par ce TP.
type MockAnalyzer struct {
	// MaxTags borne le nombre de tags auto-générés.
	MaxTags int
	// SummaryMaxRunes borne la longueur du résumé généré.
	SummaryMaxRunes int
}

// NewMockAnalyzer construit un MockAnalyzer avec des valeurs par défaut
// raisonnables (5 tags max, résumé de 160 caractères max).
func NewMockAnalyzer() *MockAnalyzer {
	return &MockAnalyzer{MaxTags: 5, SummaryMaxRunes: 160}
}

const modelName = "mock-hash-embedding-v1"

// Analyze calcule l'ensemble des enrichissements pour une note.
func (a *MockAnalyzer) Analyze(title, content string) core.EnrichmentResult {
	text := title + " " + content
	return core.EnrichmentResult{
		AutoTags:  ExtractTags(text, a.MaxTags),
		Summary:   Summarize(content, a.SummaryMaxRunes),
		Score:     Score(title, content),
		Embedding: Embedding(text, core.EmbeddingDims),
		Model:     modelName,
	}
}

// stopWords est une petite liste de mots vides français/anglais très
// courants, à exclure de l'extraction de tags. Elle n'a pas vocation à
// être exhaustive : c'est un filtre heuristique, pas un vrai NLP.
var stopWords = map[string]bool{
	"le": true, "la": true, "les": true, "de": true, "des": true, "du": true,
	"un": true, "une": true, "et": true, "en": true, "à": true, "au": true,
	"aux": true, "pour": true, "sur": true, "dans": true, "avec": true,
	"est": true, "sont": true, "ce": true, "cette": true, "ces": true,
	"que": true, "qui": true, "ne": true, "pas": true, "plus": true, "il": true,
	"elle": true, "vous": true, "nous": true, "je": true, "tu": true,
	"the": true, "and": true, "for": true, "with": true, "that": true,
	"this": true, "from": true, "have": true, "has": true, "are": true,
	"was": true, "were": true, "your": true, "you": true, "not": true,
}

// ExtractTags extrait jusqu'à max mots-clés du texte : tokenisation
// simple, filtrage des mots vides et des mots courts, puis tri par
// fréquence décroissante (et alphabétique à fréquence égale, pour un
// résultat déterministe).
func ExtractTags(text string, max int) []string {
	counts := make(map[string]int)
	for _, word := range tokenize(text) {
		if len(word) < 4 || stopWords[word] {
			continue
		}
		counts[word]++
	}

	type kv struct {
		word  string
		count int
	}
	kvs := make([]kv, 0, len(counts))
	for w, c := range counts {
		kvs = append(kvs, kv{w, c})
	}
	sort.Slice(kvs, func(i, j int) bool {
		if kvs[i].count != kvs[j].count {
			return kvs[i].count > kvs[j].count
		}
		return kvs[i].word < kvs[j].word
	})

	if max > len(kvs) {
		max = len(kvs)
	}
	tags := make([]string, 0, max)
	for _, kv := range kvs[:max] {
		tags = append(tags, kv.word)
	}
	return tags
}

// tokenize découpe un texte en mots minuscules, en ignorant toute
// ponctuation/caractère non alphabétique.
func tokenize(text string) []string {
	var words []string
	var current strings.Builder

	flush := func() {
		if current.Len() > 0 {
			words = append(words, strings.ToLower(current.String()))
			current.Reset()
		}
	}

	for _, r := range text {
		if unicode.IsLetter(r) {
			current.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()

	return words
}

// Summarize produit un résumé court : si le contenu tient déjà dans
// maxRunes, il est renvoyé tel quel ; sinon il est tronqué à la
// dernière limite de mot avant maxRunes, suivi de "…".
func Summarize(content string, maxRunes int) string {
	content = strings.TrimSpace(content)
	runes := []rune(content)
	if len(runes) <= maxRunes {
		return content
	}

	cut := string(runes[:maxRunes])
	if idx := strings.LastIndexAny(cut, " \n\t"); idx > 0 {
		cut = cut[:idx]
	}
	return strings.TrimSpace(cut) + "…"
}

// Score calcule un score heuristique dans [0, 1], combinant la longueur
// du contenu et la richesse lexicale (proportion de mots distincts).
// Ce n'est pas une mesure de qualité réelle : c'est un signal simple et
// reproductible destiné à illustrer le pipeline d'enrichissement.
func Score(title, content string) float64 {
	words := tokenize(title + " " + content)
	if len(words) == 0 {
		return 0
	}

	unique := make(map[string]bool, len(words))
	for _, w := range words {
		unique[w] = true
	}

	lengthSignal := math.Min(1, float64(len(content))/400.0)
	richnessSignal := math.Min(1, float64(len(unique))/30.0)

	score := 0.3 + 0.5*lengthSignal + 0.2*richnessSignal
	return math.Round(score*1000) / 1000
}

// Embedding produit un vecteur pseudo-aléatoire mais déterministe à
// partir du texte : chaque dimension est dérivée d'un hash FNV-1a de
// (texte, index de dimension), puis le vecteur est normalisé (norme
// euclidienne = 1) pour que la similarité cosinus reste bien définie.
// Ce n'est PAS un vrai embedding sémantique — voir le commentaire de
// package plus haut.
func Embedding(text string, dims int) []float32 {
	vec := make([]float32, dims)
	var normSq float64

	for i := 0; i < dims; i++ {
		h := fnv.New32a()
		_, _ = h.Write([]byte(text))
		_, _ = h.Write([]byte{byte(i), byte(i >> 8)})
		v := float64(h.Sum32()%2000)/1000.0 - 1.0 // dans [-1, 1)
		vec[i] = float32(v)
		normSq += v * v
	}

	norm := math.Sqrt(normSq)
	if norm == 0 {
		return vec
	}
	for i := range vec {
		vec[i] = float32(float64(vec[i]) / norm)
	}
	return vec
}
