-- 0002_indexes.up.sql
-- Index full-text (GIN) sur la colonne générée search_vector.
CREATE INDEX IF NOT EXISTS notes_search_vector_idx ON notes USING GIN (search_vector);

-- Index de tri pour le LIST paginé (les plus récentes en premier).
CREATE INDEX IF NOT EXISTS notes_created_at_idx ON notes (created_at DESC);

-- Index sur enrichment_status pour retrouver rapidement les notes en
-- attente d'enrichissement (utile pour un job de rattrapage éventuel).
CREATE INDEX IF NOT EXISTS notes_enrichment_status_idx ON notes (enrichment_status)
    WHERE enrichment_status <> 'done';

-- Index de similarité vectorielle (HNSW, cosinus). HNSW est préféré à
-- IVFFlat ici car il ne nécessite pas de données existantes pour être
-- construit efficacement (IVFFlat a besoin d'un jeu de données non vide
-- pour calibrer ses "lists"), ce qui convient mieux à des migrations
-- exécutées sur une base vide.
CREATE INDEX IF NOT EXISTS note_embeddings_hnsw_idx ON note_embeddings
    USING hnsw (embedding vector_cosine_ops);

-- Index B-tree pour les jointures et suppressions de tags par note.
CREATE INDEX IF NOT EXISTS note_tags_note_id_idx ON note_tags (note_id);
CREATE INDEX IF NOT EXISTS note_tags_tag_idx ON note_tags (tag);
