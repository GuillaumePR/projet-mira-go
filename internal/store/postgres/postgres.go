// Package postgres implémente store.Store au-dessus de PostgreSQL
// (+ extension pgvector), via database/sql et le driver pur Go
// github.com/lib/pq. La création d'une note et de ses tags est
// transactionnelle ; la recherche combine full-text (GIN) et
// similarité vectorielle (HNSW) en une seule requête hybride.
package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"notes-api/internal/core"
)

// Store est l'implémentation PostgreSQL de store.Store.
type Store struct {
	db    *sql.DB
	embed core.Embedder
}

// New construit un Store adossé à db. embed est utilisé pour calculer
// l'embedding de la requête lors d'une recherche hybride (le même
// Embedder que celui utilisé par le pipeline d'enrichissement, pour que
// note et requête vivent dans le même espace vectoriel).
func New(db *sql.DB, embed core.Embedder) *Store {
	return &Store{db: db, embed: embed}
}

func generateID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// Create insère une note et ses tags dans une unique transaction.
func (s *Store) Create(ctx context.Context, in core.CreateNoteInput) (core.Note, error) {
	id, err := generateID()
	if err != nil {
		return core.Note{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return core.Note{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed

	title := strings.TrimSpace(in.Title)
	content := strings.TrimSpace(in.Content)

	var createdAt, updatedAt time.Time
	row := tx.QueryRowContext(ctx, `
		INSERT INTO notes (id, title, content, enrichment_status)
		VALUES ($1, $2, $3, $4)
		RETURNING created_at, updated_at
	`, id, title, content, core.EnrichmentPending)
	if err := row.Scan(&createdAt, &updatedAt); err != nil {
		return core.Note{}, fmt.Errorf("insert note: %w", err)
	}

	if err := insertTags(ctx, tx, id, in.Tags, "user"); err != nil {
		return core.Note{}, err
	}

	if err := tx.Commit(); err != nil {
		return core.Note{}, fmt.Errorf("commit tx: %w", err)
	}

	return core.Note{
		ID:               id,
		Title:            title,
		Content:          content,
		Tags:             in.Tags,
		EnrichmentStatus: core.EnrichmentPending,
		CreatedAt:        createdAt,
		UpdatedAt:        updatedAt,
	}, nil
}

func insertTags(ctx context.Context, tx *sql.Tx, noteID string, tags []string, source string) error {
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO note_tags (note_id, tag, source)
			VALUES ($1, $2, $3)
			ON CONFLICT (note_id, tag) DO NOTHING
		`, noteID, tag, source); err != nil {
			return fmt.Errorf("insert tag %q: %w", tag, err)
		}
	}
	return nil
}

// Get récupère une note et ses tags.
func (s *Store) Get(ctx context.Context, id string) (core.Note, error) {
	note, err := s.scanNote(ctx, s.db.QueryRowContext(ctx, `
		SELECT id, title, content, summary, score, enrichment_status, enrichment_error, created_at, updated_at
		FROM notes WHERE id = $1
	`, id))
	if err != nil {
		return core.Note{}, err
	}

	tags, err := s.tagsFor(ctx, id)
	if err != nil {
		return core.Note{}, fmt.Errorf("load tags: %w", err)
	}
	note.Tags = tags

	return note, nil
}

func (s *Store) scanNote(ctx context.Context, row *sql.Row) (core.Note, error) {
	var n core.Note
	var summary, enrichErr sql.NullString
	var score sql.NullFloat64

	err := row.Scan(&n.ID, &n.Title, &n.Content, &summary, &score, &n.EnrichmentStatus, &enrichErr, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.Note{}, core.ErrNotFound
		}
		return core.Note{}, fmt.Errorf("scan note: %w", err)
	}

	if summary.Valid {
		n.Summary = &summary.String
	}
	if score.Valid {
		n.Score = &score.Float64
	}
	if enrichErr.Valid {
		n.EnrichmentError = &enrichErr.String
	}
	return n, nil
}

func (s *Store) tagsFor(ctx context.Context, noteID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tag FROM note_tags WHERE note_id = $1 ORDER BY tag`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tags []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// tagsForMany charge les tags de plusieurs notes en une requête et les
// regroupe par note_id, pour éviter le "N+1 query" sur List/Search.
func (s *Store) tagsForMany(ctx context.Context, noteIDs []string) (map[string][]string, error) {
	result := make(map[string][]string, len(noteIDs))
	if len(noteIDs) == 0 {
		return result, nil
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT note_id, tag FROM note_tags WHERE note_id = ANY($1) ORDER BY tag
	`, pq.Array(noteIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var noteID, tag string
		if err := rows.Scan(&noteID, &tag); err != nil {
			return nil, err
		}
		result[noteID] = append(result[noteID], tag)
	}
	return result, rows.Err()
}

// List renvoie les notes triées par date de création décroissante,
// paginées.
func (s *Store) List(ctx context.Context, params core.ListParams) ([]core.Note, int, error) {
	limit, offset := normalizePagination(params)

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM notes`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count notes: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, content, summary, score, enrichment_status, enrichment_error, created_at, updated_at
		FROM notes
		ORDER BY created_at DESC, id
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list notes: %w", err)
	}
	notes, err := s.scanNotes(rows)
	if err != nil {
		return nil, 0, err
	}

	if err := s.attachTags(ctx, notes); err != nil {
		return nil, 0, err
	}

	return notes, total, nil
}

func (s *Store) scanNotes(rows *sql.Rows) ([]core.Note, error) {
	defer rows.Close()

	var notes []core.Note
	for rows.Next() {
		var n core.Note
		var summary, enrichErr sql.NullString
		var score sql.NullFloat64
		if err := rows.Scan(&n.ID, &n.Title, &n.Content, &summary, &score, &n.EnrichmentStatus, &enrichErr, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan note row: %w", err)
		}
		if summary.Valid {
			n.Summary = &summary.String
		}
		if score.Valid {
			n.Score = &score.Float64
		}
		if enrichErr.Valid {
			n.EnrichmentError = &enrichErr.String
		}
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

func (s *Store) attachTags(ctx context.Context, notes []core.Note) error {
	if len(notes) == 0 {
		return nil
	}
	ids := make([]string, len(notes))
	for i, n := range notes {
		ids[i] = n.ID
	}
	tagsByNote, err := s.tagsForMany(ctx, ids)
	if err != nil {
		return fmt.Errorf("load tags: %w", err)
	}
	for i := range notes {
		notes[i].Tags = tagsByNote[notes[i].ID]
	}
	return nil
}

// Update applique une mise à jour partielle. Un champ non fourni
// (pointeur nil) garde sa valeur actuelle (COALESCE). La mise à jour
// remet toujours enrichment_status à "pending" : le contenu ayant pu
// changer, un nouveau job d'enrichissement doit être republié par
// l'appelant (voir handlers.NotesHandler.Update).
func (s *Store) Update(ctx context.Context, id string, in core.UpdateNoteInput) (core.Note, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return core.Note{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	var titleArg, contentArg sql.NullString
	if in.Title != nil {
		titleArg = sql.NullString{String: strings.TrimSpace(*in.Title), Valid: true}
	}
	if in.Content != nil {
		contentArg = sql.NullString{String: strings.TrimSpace(*in.Content), Valid: true}
	}

	row := tx.QueryRowContext(ctx, `
		UPDATE notes SET
			title              = COALESCE($2, title),
			content            = COALESCE($3, content),
			enrichment_status  = $4,
			enrichment_error   = NULL,
			updated_at         = now()
		WHERE id = $1
		RETURNING id, title, content, summary, score, enrichment_status, enrichment_error, created_at, updated_at
	`, id, titleArg, contentArg, core.EnrichmentPending)

	note, err := s.scanNote(ctx, row)
	if err != nil {
		return core.Note{}, err
	}

	if in.Tags != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM note_tags WHERE note_id = $1`, id); err != nil {
			return core.Note{}, fmt.Errorf("clear tags: %w", err)
		}
		if err := insertTags(ctx, tx, id, *in.Tags, "user"); err != nil {
			return core.Note{}, err
		}
		note.Tags = *in.Tags
	} else {
		tags, err := tagsForManyTx(ctx, tx, id)
		if err != nil {
			return core.Note{}, fmt.Errorf("load tags: %w", err)
		}
		note.Tags = tags
	}

	if err := tx.Commit(); err != nil {
		return core.Note{}, fmt.Errorf("commit tx: %w", err)
	}
	return note, nil
}

func tagsForManyTx(ctx context.Context, tx *sql.Tx, noteID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT tag FROM note_tags WHERE note_id = $1 ORDER BY tag`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tags []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// Delete supprime une note (cascade sur note_tags/note_embeddings via FK).
func (s *Store) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM notes WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete note: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return core.ErrNotFound
	}
	return nil
}

// SaveEnrichment persiste le résultat d'un enrichissement réussi :
// résumé, score, statut, embedding, et fusion des tags auto-générés
// avec les tags existants (les tags "user" ne sont jamais écrasés).
func (s *Store) SaveEnrichment(ctx context.Context, noteID string, result core.EnrichmentResult) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	res, err := tx.ExecContext(ctx, `
		UPDATE notes SET
			summary            = $2,
			score              = $3,
			enrichment_status  = $4,
			enrichment_error   = NULL,
			updated_at         = now()
		WHERE id = $1
	`, noteID, result.Summary, result.Score, core.EnrichmentDone)
	if err != nil {
		return fmt.Errorf("update note enrichment: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrNotFound
	}

	// Les tags "auto" précédents sont remplacés (nouvel enrichissement =
	// nouvelle extraction) ; les tags "user" ne sont jamais touchés ici.
	if _, err := tx.ExecContext(ctx, `DELETE FROM note_tags WHERE note_id = $1 AND source = 'auto'`, noteID); err != nil {
		return fmt.Errorf("clear auto tags: %w", err)
	}
	if err := insertTags(ctx, tx, noteID, result.AutoTags, "auto"); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO note_embeddings (note_id, embedding, model)
		VALUES ($1, $2::vector, $3)
		ON CONFLICT (note_id) DO UPDATE
			SET embedding = EXCLUDED.embedding, model = EXCLUDED.model, created_at = now()
	`, noteID, vectorLiteral(result.Embedding), result.Model); err != nil {
		return fmt.Errorf("upsert embedding: %w", err)
	}

	return tx.Commit()
}

// MarkEnrichmentFailed bascule enrichment_status à "failed".
func (s *Store) MarkEnrichmentFailed(ctx context.Context, noteID string, reason string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE notes SET enrichment_status = $2, enrichment_error = $3, updated_at = now()
		WHERE id = $1
	`, noteID, core.EnrichmentFailed, reason)
	if err != nil {
		return fmt.Errorf("mark enrichment failed: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrNotFound
	}
	return nil
}

func normalizePagination(params core.ListParams) (limit, offset int) {
	limit = params.Limit
	if limit <= 0 {
		limit = core.DefaultLimit
	}
	if limit > core.MaxLimit {
		limit = core.MaxLimit
	}
	offset = params.Offset
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// vectorLiteral formate un []float32 au format texte attendu par
// pgvector pour un cast explicite : "[0.1,0.2,...]".
func vectorLiteral(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%g", x)
	}
	b.WriteByte(']')
	return b.String()
}
