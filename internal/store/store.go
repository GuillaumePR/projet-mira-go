package store

import (
	"context"

	"notes-api/internal/core"
)

// Store est l'interface consommée par la couche HTTP et par le pipeline
// d'enrichissement. Elle est implémentée par MemoryStore (tests rapides,
// sans dépendance externe) et par postgres.Store (implémentation de
// production, adossée à PostgreSQL + pgvector).
type Store interface {
	Create(ctx context.Context, in core.CreateNoteInput) (core.Note, error)
	Get(ctx context.Context, id string) (core.Note, error)
	List(ctx context.Context, params core.ListParams) ([]core.Note, int, error)
	Update(ctx context.Context, id string, in core.UpdateNoteInput) (core.Note, error)
	Delete(ctx context.Context, id string) error

	// Search effectue une recherche hybride : texte intégral (full-text)
	// combiné à la similarité vectorielle quand des embeddings sont
	// disponibles. L'implémentation en mémoire retombe sur une simple
	// recherche par sous-chaîne (pas d'embeddings côté MemoryStore).
	Search(ctx context.Context, query string, params core.ListParams) ([]core.Note, int, error)

	// SaveEnrichment persiste le résultat d'un job d'enrichissement
	// réussi et bascule enrichment_status à "done".
	SaveEnrichment(ctx context.Context, noteID string, result core.EnrichmentResult) error

	// MarkEnrichmentFailed bascule enrichment_status à "failed" et
	// enregistre la raison de l'échec (timeout, erreur applicative...).
	MarkEnrichmentFailed(ctx context.Context, noteID string, reason string) error
}
