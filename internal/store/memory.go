// Package store fournit les implémentations de persistance.
// Pour l'instant, seul un stockage en mémoire (map protégée par un mutex)
// est disponible ; l'interface Store permet de le remplacer plus tard
// (Postgres, etc.) sans toucher aux handlers HTTP.
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strings"
	"sync"
	"time"

	"notes-api/internal/core"
)

// Store est l'interface consommée par la couche HTTP. Elle est définie
// dans store.go, aux côtés de cette implémentation en mémoire et de
// l'implémentation PostgreSQL (internal/store/postgres).

// MemoryStore est une implémentation de Store en mémoire, protégée par un
// sync.RWMutex. Elle n'est pas persistante : toutes les données sont
// perdues au redémarrage du processus.
//
// Elle sert uniquement aux tests unitaires rapides des handlers HTTP :
// l'API de production (cmd/api) utilise toujours postgres.Store. La
// recherche hybride texte+vecteur n'a pas de sens sans base vectorielle ;
// Search() retombe ici sur une recherche par sous-chaîne simple.
type MemoryStore struct {
	mu        sync.RWMutex
	notes     map[string]core.Note
	embedding map[string][]float32 // conservé pour d'éventuels tests, non exploité par Search
}

// NewMemoryStore crée un store en mémoire vide, prêt à l'emploi.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		notes:     make(map[string]core.Note),
		embedding: make(map[string][]float32),
	}
}

// generateID produit un identifiant hexadécimal aléatoire de 16 caractères.
func generateID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// Create insère une nouvelle note et renvoie la note créée (avec son ID
// et ses timestamps renseignés).
func (s *MemoryStore) Create(ctx context.Context, in core.CreateNoteInput) (core.Note, error) {
	id, err := generateID()
	if err != nil {
		return core.Note{}, err
	}

	now := time.Now().UTC()
	note := core.Note{
		ID:               id,
		Title:            strings.TrimSpace(in.Title),
		Content:          strings.TrimSpace(in.Content),
		Tags:             in.Tags,
		EnrichmentStatus: core.EnrichmentPending,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.notes[id] = note

	return note, nil
}

// Get renvoie la note correspondant à id, ou core.ErrNotFound.
func (s *MemoryStore) Get(ctx context.Context, id string) (core.Note, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	note, ok := s.notes[id]
	if !ok {
		return core.Note{}, core.ErrNotFound
	}
	return note, nil
}

// List renvoie les notes triées par date de création décroissante
// (les plus récentes en premier), avec pagination, ainsi que le nombre
// total de notes disponibles (avant pagination).
func (s *MemoryStore) List(ctx context.Context, params core.ListParams) ([]core.Note, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	all := s.sortedNotesLocked()
	return paginate(all, params), len(all), nil
}

// Update applique une modification partielle à la note id et renvoie la
// note mise à jour, ou core.ErrNotFound si elle n'existe pas.
func (s *MemoryStore) Update(ctx context.Context, id string, in core.UpdateNoteInput) (core.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	note, ok := s.notes[id]
	if !ok {
		return core.Note{}, core.ErrNotFound
	}

	if in.Title != nil {
		note.Title = strings.TrimSpace(*in.Title)
	}
	if in.Content != nil {
		note.Content = strings.TrimSpace(*in.Content)
	}
	if in.Tags != nil {
		note.Tags = *in.Tags
	}
	note.EnrichmentStatus = core.EnrichmentPending
	note.EnrichmentError = nil
	note.UpdatedAt = time.Now().UTC()

	s.notes[id] = note
	return note, nil
}

// Delete supprime la note id, ou renvoie core.ErrNotFound si elle
// n'existe pas.
func (s *MemoryStore) Delete(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.notes[id]; !ok {
		return core.ErrNotFound
	}
	delete(s.notes, id)
	return nil
}

// SaveEnrichment persiste le résultat d'un enrichissement réussi.
func (s *MemoryStore) SaveEnrichment(ctx context.Context, noteID string, result core.EnrichmentResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	note, ok := s.notes[noteID]
	if !ok {
		return core.ErrNotFound
	}

	summary := result.Summary
	score := result.Score
	note.Summary = &summary
	note.Score = &score
	note.EnrichmentStatus = core.EnrichmentDone
	note.EnrichmentError = nil
	note.UpdatedAt = time.Now().UTC()

	// Fusionne les tags auto avec les tags existants, sans doublon.
	existing := make(map[string]bool, len(note.Tags))
	for _, t := range note.Tags {
		existing[t] = true
	}
	for _, t := range result.AutoTags {
		if !existing[t] {
			note.Tags = append(note.Tags, t)
			existing[t] = true
		}
	}

	s.notes[noteID] = note
	s.embedding[noteID] = result.Embedding
	return nil
}

// MarkEnrichmentFailed bascule enrichment_status à "failed".
func (s *MemoryStore) MarkEnrichmentFailed(ctx context.Context, noteID string, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	note, ok := s.notes[noteID]
	if !ok {
		return core.ErrNotFound
	}

	note.EnrichmentStatus = core.EnrichmentFailed
	note.EnrichmentError = &reason
	note.UpdatedAt = time.Now().UTC()
	s.notes[noteID] = note
	return nil
}

// Search effectue une recherche texte simple (sous-chaîne, insensible à
// la casse) sur le titre et le contenu des notes.
func (s *MemoryStore) Search(ctx context.Context, query string, params core.ListParams) ([]core.Note, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(query))
	all := s.sortedNotesLocked()

	if q == "" {
		return paginate(all, params), 0, nil
	}

	var matches []core.Note
	for _, n := range all {
		if strings.Contains(strings.ToLower(n.Title), q) || strings.Contains(strings.ToLower(n.Content), q) {
			matches = append(matches, n)
		}
	}

	return paginate(matches, params), len(matches), nil
}

// sortedNotesLocked renvoie une copie de toutes les notes triées par
// CreatedAt décroissant. Doit être appelée avec s.mu au moins en
// lecture.
func (s *MemoryStore) sortedNotesLocked() []core.Note {
	all := make([]core.Note, 0, len(s.notes))
	for _, n := range s.notes {
		all = append(all, n)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].ID < all[j].ID
		}
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	return all
}

// paginate applique limit/offset à une slice de notes déjà triée.
func paginate(all []core.Note, params core.ListParams) []core.Note {
	offset := params.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= len(all) {
		return []core.Note{}
	}

	limit := params.Limit
	if limit <= 0 {
		limit = core.DefaultLimit
	}
	if limit > core.MaxLimit {
		limit = core.MaxLimit
	}

	end := offset + limit
	if end > len(all) {
		end = len(all)
	}

	out := make([]core.Note, end-offset)
	copy(out, all[offset:end])
	return out
}
