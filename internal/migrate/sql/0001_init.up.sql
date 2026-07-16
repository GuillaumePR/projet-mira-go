-- 0001_init.up.sql
-- Schéma initial : notes, tags associés, embeddings pour la recherche
-- vectorielle. Nécessite l'extension pgvector (paquet Debian/Ubuntu
-- `postgresql-16-pgvector`, ou compilée depuis https://github.com/pgvector/pgvector).

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS notes (
    id                 TEXT PRIMARY KEY,
    title              TEXT NOT NULL,
    content            TEXT NOT NULL,
    summary            TEXT,
    score              DOUBLE PRECISION,
    enrichment_status  TEXT NOT NULL DEFAULT 'pending'
                        CHECK (enrichment_status IN ('pending', 'done', 'failed')),
    enrichment_error   TEXT,
    -- Colonne générée : recalculée automatiquement par Postgres à
    -- chaque INSERT/UPDATE, pas besoin de trigger applicatif.
    search_vector      TSVECTOR GENERATED ALWAYS AS (
                            to_tsvector('french', coalesce(title, '') || ' ' || coalesce(content, ''))
                        ) STORED,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Tags : "user" = fournis par le client à la création/mise à jour,
-- "auto" = ajoutés par le pipeline d'enrichissement. La distinction
-- évite que l'enrichissement écrase les tags saisis manuellement.
CREATE TABLE IF NOT EXISTS note_tags (
    note_id  TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
    tag      TEXT NOT NULL,
    source   TEXT NOT NULL DEFAULT 'user' CHECK (source IN ('user', 'auto')),
    PRIMARY KEY (note_id, tag)
);

-- Un embedding par note (recalculé à chaque enrichissement réussi).
-- Dimension 16 : volontairement petite car l'enrichissement de ce TP
-- utilise un générateur d'embedding "mock" déterministe (voir
-- internal/enrichment), pas un vrai modèle. La dimension est isolée
-- dans une constante Go (enrichment.EmbeddingDims) si besoin de la
-- changer.
CREATE TABLE IF NOT EXISTS note_embeddings (
    note_id     TEXT PRIMARY KEY REFERENCES notes(id) ON DELETE CASCADE,
    embedding   vector(16) NOT NULL,
    model       TEXT NOT NULL DEFAULT 'mock-hash-embedding-v1',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
