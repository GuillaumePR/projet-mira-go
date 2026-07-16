// Package core contient les modèles et la logique métier indépendants
// de tout détail de transport (HTTP) ou de stockage.
package core

import "time"

// Note représente une note textuelle.
type Note struct {
	ID               string           `json:"id"`
	Title            string           `json:"title"`
	Content          string           `json:"content"`
	Tags             []string         `json:"tags,omitempty"`
	Summary          *string          `json:"summary,omitempty"`
	Score            *float64         `json:"score,omitempty"`
	EnrichmentStatus EnrichmentStatus `json:"enrichment_status"`
	EnrichmentError  *string          `json:"enrichment_error,omitempty"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

// EnrichmentStatus représente l'état du pipeline d'enrichissement
// asynchrone pour une note donnée.
type EnrichmentStatus string

const (
	// EnrichmentPending : la note vient d'être créée/modifiée, le job
	// d'enrichissement a été publié mais n'a pas encore été traité.
	EnrichmentPending EnrichmentStatus = "pending"
	// EnrichmentDone : l'enrichissement (tags auto, résumé, score,
	// embedding) a été calculé et persisté avec succès.
	EnrichmentDone EnrichmentStatus = "done"
	// EnrichmentFailed : le job a échoué (timeout, erreur, etc.) ;
	// enrichment_error contient un message expliquant pourquoi.
	EnrichmentFailed EnrichmentStatus = "failed"
)

// CreateNoteInput est le payload attendu pour la création d'une note.
type CreateNoteInput struct {
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Tags    []string `json:"tags,omitempty"`
}

// UpdateNoteInput est le payload attendu pour une mise à jour partielle
// (PATCH). Les pointeurs permettent de distinguer "champ absent" de
// "champ remis à la valeur zéro".
type UpdateNoteInput struct {
	Title   *string   `json:"title,omitempty"`
	Content *string   `json:"content,omitempty"`
	Tags    *[]string `json:"tags,omitempty"`
}

// ListParams contient les paramètres de pagination pour le listing.
type ListParams struct {
	Limit  int
	Offset int
}

// EnrichmentResult est le résultat produit par le pipeline
// d'enrichissement pour une note, à persister par le store.
type EnrichmentResult struct {
	AutoTags  []string
	Summary   string
	Score     float64
	Embedding []float32
	Model     string
}

// Embedder calcule un vecteur d'embedding pour un texte donné. Défini
// ici (plutôt que dans le package enrichment) pour que internal/store
// puisse en dépendre sans créer de cycle d'import : c'est cmd/api qui
// injecte l'implémentation concrète (enrichment.Embedding) dans le
// store Postgres, au moment du câblage.
type Embedder func(text string, dims int) []float32

const (
	// EmbeddingDims est la dimension des vecteurs d'embedding stockés
	// (colonne `vector(16)` en base, index HNSW associé).
	EmbeddingDims = 16

	// DefaultLimit est la valeur de pagination appliquée si le client
	// ne fournit pas de "limit".
	DefaultLimit = 20
	// MaxLimit est la valeur maximale acceptée pour "limit", afin
	// d'éviter qu'un client ne demande un jeu de résultats trop large.
	MaxLimit = 100

	MaxTitleLen   = 200
	MaxContentLen = 10_000
	MaxTagLen     = 50
	MaxTagsCount  = 20
)
