Les fichiers de migration SQL vivent dans `internal/migrate/sql/`
(contrainte de `go:embed`, qui ne peut pas référencer un dossier parent).
C'est la seule source de vérité — consultez ce dossier pour le schéma.

Pour les appliquer manuellement avec `psql` (hors binaire Go) :

    psql "$DATABASE_URL" -f internal/migrate/sql/0001_init.up.sql
    psql "$DATABASE_URL" -f internal/migrate/sql/0002_indexes.up.sql

En pratique, ce n'est pas nécessaire : `cmd/api` les applique
automatiquement au démarrage (voir internal/migrate).
