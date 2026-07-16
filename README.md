# API Notes — Projet fil rouge

API REST de gestion de notes avec **stockage PostgreSQL**, **enrichissement
automatique asynchrone** (tags, résumé, score, embedding) et **recherche
hybride** (full-text + similarité vectorielle).

## Sommaire

- [Démarrage rapide](#démarrage-rapide)
- [Architecture](#architecture)
- [1. PostgreSQL](#1-postgresql)
- [2. Enrichissement automatique](#2-enrichissement-automatique)
- [3. Recherche hybride](#3-recherche-hybride)
- [Routes HTTP](#routes-http)
- [CLI](#cli)
- [Configuration (variables d'environnement)](#configuration-variables-denvironnement)
- [Tests](#tests)
- [Spec OpenAPI](#spec-openapi)
- [Limitations connues](#limitations-connues)

## Démarrage rapide

**Avec Docker Compose** :

```bash
docker compose up --build
```

**En local**, avec un PostgreSQL déjà accessible et l'extension `pgvector`
installée (paquet `postgresql-16-pgvector` sur Debian/Ubuntu, ou voir
[pgvector/pgvector](https://github.com/pgvector/pgvector)) :

```bash
createdb notes_db
psql notes_db -c "CREATE EXTENSION vector;"

export DATABASE_URL="postgres://user:pass@localhost:5432/notes_db?sslmode=disable"
go run ./cmd/api
```

Les migrations SQL (schéma + index) sont appliquées **automatiquement au
démarrage**

CLI :

```bash
go run ./cmd/cli create --title "Courses" --content "Acheter du pain et du lait" --tags maison
go run ./cmd/cli list
go run ./cmd/cli search pain
```

## Architecture

```
cmd/api/                       point d'entrée serveur (wiring, config, graceful shutdown)
cmd/cli/                       client CLI — parle uniquement à l'API HTTP (voir plus bas)
internal/core/                  modèles métier, validation, erreurs de domaine, EnrichmentResult
internal/store/                  interface Store (contrat commun)
internal/store/memory.go         implémentation en mémoire — réservée aux tests unitaires rapides
internal/store/postgres/         implémentation PostgreSQL (database/sql + lib/pq), transactions, recherche hybride
internal/migrate/                exécuteur de migrations SQL embarqué (go:embed), sans dépendance externe
internal/migrate/sql/            fichiers de migration *.up.sql / *.down.sql
internal/enrichment/             pipeline d'enrichissement : analyse "mock" + pool de workers bornés
internal/http/                    assemblage du routeur (mux + middlewares)
internal/http/handlers/           handlers HTTP ( + publication des jobs)
internal/http/middleware/         request ID, logging structuré, recovery, timeout
api/openapi.yaml                  spec OpenAPI 3.0 à jour
docker-compose.yml, Dockerfile    environnement complet Postgres+pgvector+API
```

## 1. PostgreSQL

### Schéma

Trois tables (`internal/migrate/sql/0001_init.up.sql`) :

- **`notes`** : `id, title, content, summary, score, enrichment_status,
enrichment_error, search_vector (colonne générée tsvector), created_at,
updated_at`.
- **`note_tags`** : `(note_id, tag)` avec une colonne `source` (`user` /
  `auto`) — les tags saisis par le client et les tags auto-générés par
  l'enrichissement cohabitent sans jamais s'écraser mutuellement.
- **`note_embeddings`** : un embedding `vector(16)` par note (dimension
  volontairement petite, voir [§2](#2-enrichissement-automatique)),
  `model`, `created_at`.

### Index (`0002_indexes.up.sql`)

- `GIN` sur `notes.search_vector` (recherche full-text).
- `B-tree` sur `notes.created_at DESC` (tri du LIST).
- `B-tree` partiel sur `enrichment_status` (retrouver les notes non
  encore enrichies).
- `HNSW` (cosinus) sur `note_embeddings.embedding` (recherche
  vectorielle). HNSW a été préféré à IVFFlat car il ne nécessite pas de
  données existantes pour être construit efficacement — IVFFlat a besoin
  d'un jeu de données non vide pour calibrer ses "lists", ce qui ne
  convient pas à une migration exécutée sur une base vide.

### Migrations

Les fichiers vivent dans `internal/migrate/sql/` (contrainte technique de
`go:embed`, qui ne peut pas référencer un dossier parent). `cmd/api` les
exécute automatiquement au démarrage via `internal/migrate` : chaque
migration tourne dans sa propre transaction, et une table
`schema_migrations` garantit l'idempotence (relancer le binaire ne
réapplique pas une migration déjà passée).

Pour les appliquer manuellement (`psql`) :

```bash
psql "$DATABASE_URL" -f internal/migrate/sql/0001_init.up.sql
psql "$DATABASE_URL" -f internal/migrate/sql/0002_indexes.up.sql
```

### Repository (`internal/store/postgres`)

Implémentation de l'interface `store.Store` via `database/sql` +
[`github.com/lib/pq`](https://github.com/lib/pq) (driver pur Go, sans
dépendance transitive). **`Create` insère la note et ses tags dans une
seule transaction** (`BeginTx` / `Commit` / `Rollback` différé) : soit les
deux réussissent, soit aucun n'est persisté.

`Update` applique un `COALESCE` par champ (un champ non fourni garde sa
valeur actuelle) et remet systématiquement `enrichment_status` à
`pending`, puisqu'un contenu modifié doit être ré-enrichi.

## 2. Enrichissement automatique

### Déclenchement

À chaque `POST /api/v1/notes` ou `PATCH /api/v1/notes/{id}` **réussi**,
le handler publie un `enrichment.Job{NoteID: ...}` dans le pool
(`internal/http/handlers/notes.go: publishEnrichment`). **L'écriture en
base reste synchrone et rapide** : la réponse HTTP part immédiatement,
avec `enrichment_status: "pending"`.

### Pool de workers

`internal/enrichment/pool.go` :

- Un **channel bufferisé** (`ENRICHMENT_QUEUE_SIZE`, défaut 256) reçoit
  les jobs. `Enqueue` est **non bloquant** : si la file est pleine, le
  job est simplement abandonné (avec un log d'avertissement) plutôt que
  de ralentir la requête HTTP — l'enrichissement est du best-effort
  asynchrone, jamais un chemin critique.
- Un nombre fixe de goroutines (`ENRICHMENT_WORKERS`, défaut 4)
  consomment le channel en parallèle.
- Chaque job est traité avec un **`context.WithTimeout`**
  (`ENRICHMENT_TIMEOUT`, défaut 10s) : si l'analyse dépasse ce délai (ou
  échoue), la note est marquée `enrichment_status: "failed"` avec un
  message dans `enrichment_error`, sans jamais faire échouer la requête
  HTTP d'origine (déjà répondue depuis longtemps).
- `Stop()` ferme le channel et attend (`sync.WaitGroup`) que les workers
  terminent leur job en cours — utilisé lors de l'arrêt propre du
  serveur (SIGINT/SIGTERM).

### Analyse ("mock")

`internal/enrichment/analyze.go` calcule, **sans appel réseau ni clé
API**, un résultat déterministe et testable unitairement :

- **Tags** : tokenisation simple, filtrage des mots vides/courts, tri par
  fréquence — les 5 mots les plus significatifs.
- **Résumé court** : le contenu tel quel s'il est déjà court, sinon
  tronqué à la dernière limite de mot avant 160 caractères + "…".
- **Score** : heuristique dans `[0, 1]` combinant longueur du contenu et
  richesse lexicale (proportion de mots distincts).
- **Embedding** : vecteur de dimension 16, dérivé d'un hash FNV-1a
  déterministe de `(texte, index de dimension)`, puis normalisé (norme
  euclidienne = 1) pour que la similarité cosinus soit bien définie.

Ce n'est **pas** un vrai modèle sémantique — voir
[Limitations connues](#limitations-connues).

### Résultat persisté

`Store.SaveEnrichment` (transaction) :

- Met à jour `summary`, `score`, `enrichment_status = 'done'` sur `notes`.
- Remplace les tags `source = 'auto'` par les nouveaux (les tags
  `source = 'user'` ne sont **jamais** touchés par l'enrichissement).
- `UPSERT` l'embedding dans `note_embeddings`.

## 3. Recherche hybride

`GET /api/v1/search?q=...` (`internal/store/postgres/search.go`) combine :

- **Full-text** : `ts_rank(search_vector, plainto_tsquery('french', q))`.
- **Vectoriel** : `1 - (embedding <=> query_embedding)` (similarité
  cosinus pgvector), où `query_embedding` est calculé avec le même
  `Embedder` que celui utilisé pour enrichir les notes.

Une note est incluse si elle matche le texte **ou** si sa similarité
vectorielle dépasse un seuil (`vectorSimilarityFloor`, actuellement 0.6 —
volontairement haut car l'embedding mock n'est pas sémantique ; avec un
vrai modèle, 0.3-0.4 est plus courant). Le tri final combine les deux
scores : `0.6 × text_rank + 0.4 × vector_similarity`.

La requête s'exécute en deux temps : une CTE calcule les scores et
sélectionne les identifiants pertinents (paginés), puis une seconde
requête charge les notes complètes dans cet ordre — ce qui évite les
pièges de `GROUP BY` avec agrégation de tags dans la requête de scoring.

## Routes HTTP

Avec le champ `enrichment_status` en plus sur `Note`.

| Méthode | Route                  | Description                                       |
| ------- | ---------------------- | ------------------------------------------------- |
| POST    | `/api/v1/notes`        | Créer une note (+ publie un job d'enrichissement) |
| GET     | `/api/v1/notes`        | Lister les notes (pagination)                     |
| GET     | `/api/v1/notes/{id}`   | Récupérer une note                                |
| PATCH   | `/api/v1/notes/{id}`   | Mettre à jour partiellement (+ republie un job)   |
| DELETE  | `/api/v1/notes/{id}`   | Supprimer une note                                |
| GET     | `/api/v1/search?q=...` | Recherche hybride full-text + vecteur             |
| GET     | `/healthz`             | Sonde de liveness                                 |

### Exemple : cycle de vie complet

```bash
# 1. création — réponse immédiate, enrichment_status = "pending"
curl -X POST localhost:8080/api/v1/notes \
  -H 'Content-Type: application/json' \
  -d '{"title":"Kubernetes en prod","content":"Guide de déploiement, autoscaling et monitoring Kubernetes.","tags":["infra"]}'

# {"data":{"id":"f6cf...","enrichment_status":"pending", "tags":["infra"], ...}}

# 2. quelques dizaines de ms plus tard : enrichi
curl localhost:8080/api/v1/notes/f6cf...
# {"data":{..., "enrichment_status":"done",
#           "tags":["infra","deploiement","kubernetes","monitoring","autoscaling"],
#           "summary":"Guide de déploiement, autoscaling et monitoring Kubernetes.",
#           "score":0.63}}

# 3. recherche hybride
curl "localhost:8080/api/v1/search?q=kubernetes"
```

### Modèle `Note` (mis à jour)

```json
{
  "id": "f6cf093ee9ceeefb",
  "title": "Kubernetes en prod",
  "content": "Guide de déploiement, autoscaling et monitoring Kubernetes.",
  "tags": ["infra", "deploiement", "kubernetes", "monitoring", "autoscaling"],
  "summary": "Guide de déploiement, autoscaling et monitoring Kubernetes.",
  "score": 0.63,
  "enrichment_status": "done",
  "created_at": "2026-07-15T16:15:46Z",
  "updated_at": "2026-07-15T16:15:47Z"
}
```

`enrichment_status` vaut `pending`, `done` ou `failed` ; `enrichment_error`
n'apparaît (et n'est non-null) que si `failed`.

Les codes d'erreur (400/404/405/500/503) sont inchangés.

## CLI

La CLI (`cmd/cli`) **ne lit/écrit plus aucun fichier
JSONL local** : chaque commande fait un appel HTTP vers l'API. C'est la
seule façon de garantir que toute note créée ou modifiée déclenche bien
l'enrichissement côté serveur (un accès direct au fichier ou à la base
contournerait le pool de workers).

```bash
export NOTES_API_URL=http://localhost:8080   # défaut

go run ./cmd/cli create --title "Courses" --content "Acheter du pain" --tags maison
go run ./cmd/cli list --limit 10 --offset 0
go run ./cmd/cli get <id>
go run ./cmd/cli update <id> --title "Courses (urgent)"
go run ./cmd/cli delete <id>
go run ./cmd/cli search kubernetes
```

## Configuration (variables d'environnement)

| Variable                | Défaut                                                                   | Description                                                                       |
| ----------------------- | ------------------------------------------------------------------------ | --------------------------------------------------------------------------------- |
| `API_ADDR`              | `:8080`                                                                  | Adresse d'écoute du serveur HTTP                                                  |
| `STORE_DRIVER`          | `postgres`                                                               | `postgres` (production) ou `memory` (dépannage/démo sans base — voir limitations) |
| `DATABASE_URL`          | `postgres://notes_app:notes_app@localhost:5432/notes_db?sslmode=disable` | DSN PostgreSQL                                                                    |
| `ENRICHMENT_WORKERS`    | `4`                                                                      | Nombre de workers du pool d'enrichissement                                        |
| `ENRICHMENT_QUEUE_SIZE` | `256`                                                                    | Capacité du channel de jobs                                                       |
| `ENRICHMENT_TIMEOUT`    | `10s`                                                                    | Timeout par job (`context.WithTimeout`)                                           |
| `NOTES_API_URL` (CLI)   | `http://localhost:8080`                                                  | URL de base utilisée par `cmd/cli`                                                |

## Tests

```bash
# Tests unitaires (aucune dépendance externe, aucune base requise)
go test ./...

# Tests d'intégration PostgreSQL (nécessitent une base + pgvector)
createdb notes_db_test && psql notes_db_test -c "CREATE EXTENSION vector;"
DATABASE_URL="postgres://user:pass@localhost/notes_db_test?sslmode=disable" \
  go test -tags=integration ./internal/store/postgres/...
```

Couverture :

- `internal/enrichment/analyze_test.go` : extraction de tags, résumé,
  score, embedding — tous purs et déterministes (aucune I/O).
- `internal/http/handlers/notes_test.go` : create (succès + 400), get
  404, JSON malformé, chemin heureux create→get (store en mémoire, toujours pertinent pour tester le contrat HTTP sans
  dépendre de Postgres).
- `internal/store/postgres/postgres_integration_test.go` (tag
  `integration`) : CRUD complet, fusion des tags user/auto lors de
  l'enrichissement, recherche full-text, marquage d'échec — validés
  contre une vraie instance PostgreSQL + pgvector.

Tout ce qui précède a été exécuté et vérifié contre une vraie instance
PostgreSQL 16 + pgvector 0.6 pendant le développement (schéma,
migrations, transactions, pipeline d'enrichissement bout en bout,
recherche hybride, CLI).

## Spec OpenAPI

[`api/openapi.yaml`](./api/openapi.yaml), mise à jour avec les champs
`summary`, `score`, `enrichment_status`, `enrichment_error` et la
description de la recherche hybride. Les handlers portent des
annotations [swaggo](https://github.com/swaggo/swag) permettant de la
régénérer automatiquement dans un environnement avec accès réseau
complet à `golang.org/x/...` (bloqué dans le sandbox — voir `db/README.md` et le commentaire en tête de `cmd/api/main.go`) :

```bash
go install github.com/swaggo/swag/cmd/swag@latest
swag init -g cmd/api/main.go -o api/generated
```

## Limitations connues

- **Embeddings "mock"** : `internal/enrichment/analyze.go` ne produit pas
  de vrai embedding sémantique (pas d'appel à un modèle). C'est un hash
  déterministe. Le mécanisme SQL (opérateur `<=>` de pgvector, index
  HNSW, pondération hybride) est en revanche fonctionnellement complet
  et testé — brancher un vrai modèle (OpenAI, Voyage, un modèle local...)
  ne nécessite de changer que `enrichment.Analyzer` (interface déjà
  isolée à cet effet) et la dimension `core.EmbeddingDims` /
  `vector(16)` en migration.
- **Pas de rattrapage automatique** des notes restées `pending` après un
  crash du serveur entre l'écriture en base et la publication du job (la
  fenêtre est très courte, mais elle existe). L'index partiel sur
  `enrichment_status <> 'done'` est prévu pour faciliter un futur job de
  rattrapage périodique.
- **`STORE_DRIVER=memory`** existe uniquement pour ne jamais bloquer un
  développeur sans base sous la main ; il perd toute persistance et
  n'implémente pas la recherche vectorielle (repli sur une recherche par
  sous-chaîne). Et `cmd/api` par défaut, utilisent PostgreSQL.
