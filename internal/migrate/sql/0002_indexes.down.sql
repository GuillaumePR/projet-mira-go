-- 0002_indexes.down.sql
DROP INDEX IF EXISTS note_tags_tag_idx;
DROP INDEX IF EXISTS note_tags_note_id_idx;
DROP INDEX IF EXISTS note_embeddings_hnsw_idx;
DROP INDEX IF EXISTS notes_enrichment_status_idx;
DROP INDEX IF EXISTS notes_created_at_idx;
DROP INDEX IF EXISTS notes_search_vector_idx;
