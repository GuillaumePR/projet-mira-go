package postgres

import (
	"context"
	"fmt"

	"github.com/lib/pq"

	"notes-api/internal/core"
)

// searchWeightText et searchWeightVector pondèrent la combinaison entre
// le score plein-texte (ts_rank) et la similarité vectorielle
// (cosinus) dans le score final utilisé pour trier les résultats.
const (
	searchWeightText   = 0.6
	searchWeightVector = 0.4
	// vectorSimilarityFloor : en dessous de ce seuil de similarité
	// cosinus, une note n'est pas considérée comme un match "sémantique"
	// (elle peut toujours matcher par le texte). Fixé haut (0.6) car
	// l'Embedder de ce TP est un mock non sémantique (voir
	// internal/enrichment/analyze.go) : un seuil bas laisserait passer
	// du bruit. Avec un vrai modèle d'embeddings, ce seuil peut être
	// abaissé (0.3-0.4 est une valeur usuelle pour du cosinus sémantique).
	vectorSimilarityFloor = 0.6
)

// Search effectue une recherche hybride : les notes qui matchent le
// texte intégral (full-text, `@@`) OU dont l'embedding est suffisamment
// proche (similarité cosinus) de l'embedding de la requête sont
// classées par une combinaison pondérée des deux scores.
//
// L'embedding de la requête est calculé avec le même Embedder que celui
// utilisé pour enrichir les notes (s.embed), afin que note et requête
// vivent dans le même espace vectoriel.
func (s *Store) Search(ctx context.Context, query string, params core.ListParams) ([]core.Note, int, error) {
	limit, offset := normalizePagination(params)
	queryEmbedding := vectorLiteral(s.embed(query, core.EmbeddingDims))

	const scoredCTE = `
		WITH scored AS (
			SELECT
				n.id,
				COALESCE(ts_rank(n.search_vector, plainto_tsquery('french', $1)), 0) AS text_rank,
				CASE
					WHEN e.embedding IS NOT NULL THEN 1 - (e.embedding <=> $2::vector)
					ELSE 0
				END AS vec_sim
			FROM notes n
			LEFT JOIN note_embeddings e ON e.note_id = n.id
			WHERE n.search_vector @@ plainto_tsquery('french', $1)
			   OR (e.embedding IS NOT NULL AND (1 - (e.embedding <=> $2::vector)) > $3)
		)
	`

	var total int
	countQuery := scoredCTE + `SELECT count(*) FROM scored`
	if err := s.db.QueryRowContext(ctx, countQuery, query, queryEmbedding, vectorSimilarityFloor).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count search results: %w", err)
	}
	if total == 0 {
		return []core.Note{}, 0, nil
	}

	rankedQuery := scoredCTE + fmt.Sprintf(`
		SELECT id
		FROM scored
		ORDER BY (%f * text_rank + %f * vec_sim) DESC, id
		LIMIT $4 OFFSET $5
	`, searchWeightText, searchWeightVector)

	rows, err := s.db.QueryContext(ctx, rankedQuery, query, queryEmbedding, vectorSimilarityFloor, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("rank search results: %w", err)
	}
	var orderedIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, 0, fmt.Errorf("scan ranked id: %w", err)
		}
		orderedIDs = append(orderedIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()

	if len(orderedIDs) == 0 {
		return []core.Note{}, total, nil
	}

	notes, err := s.notesByIDsOrdered(ctx, orderedIDs)
	if err != nil {
		return nil, 0, err
	}

	if err := s.attachTags(ctx, notes); err != nil {
		return nil, 0, err
	}

	return notes, total, nil
}

// notesByIDsOrdered charge les notes correspondant à ids et les renvoie
// dans le même ordre que ids (l'ordre de pertinence calculé par Search).
func (s *Store) notesByIDsOrdered(ctx context.Context, ids []string) ([]core.Note, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, content, summary, score, enrichment_status, enrichment_error, created_at, updated_at
		FROM notes
		WHERE id = ANY($1)
	`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("load notes by id: %w", err)
	}
	byID := make(map[string]core.Note, len(ids))
	scanned, err := s.scanNotes(rows)
	if err != nil {
		return nil, err
	}
	for _, n := range scanned {
		byID[n.ID] = n
	}

	ordered := make([]core.Note, 0, len(ids))
	for _, id := range ids {
		if n, ok := byID[id]; ok {
			ordered = append(ordered, n)
		}
	}
	return ordered, nil
}
