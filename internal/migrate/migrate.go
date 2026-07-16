// Package migrate fournit un exécuteur de migrations SQL minimaliste,
// sans dépendance externe. Les fichiers *.up.sql du dossier db/migrations
// sont embarqués dans le binaire via go:embed et exécutés dans l'ordre
// lexicographique de leur préfixe numérique. Les migrations déjà
// appliquées sont suivies dans la table schema_migrations, ce qui rend
// l'exécution idempotente : relancer le binaire ne réapplique pas une
// migration déjà passée.
package migrate

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
)

//go:embed sql/*.sql
var embeddedMigrations embed.FS

type migration struct {
	version string // ex. "0001_init"
	name    string
	upSQL   string
}

// Run applique toutes les migrations *.up.sql non encore exécutées,
// dans l'ordre de leur nom de fichier. Chaque migration est appliquée
// dans sa propre transaction.
func Run(db *sql.DB, logger *slog.Logger) error {
	if err := ensureMigrationsTable(db); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	migrations, err := loadMigrations()
	if err != nil {
		return fmt.Errorf("load embedded migrations: %w", err)
	}

	applied, err := appliedVersions(db)
	if err != nil {
		return fmt.Errorf("list applied migrations: %w", err)
	}

	for _, m := range migrations {
		if applied[m.version] {
			logger.Debug("migration already applied, skipping", "version", m.version)
			continue
		}

		logger.Info("applying migration", "version", m.version)
		if err := applyOne(db, m); err != nil {
			return fmt.Errorf("apply migration %s: %w", m.version, err)
		}
	}

	return nil
}

func ensureMigrationsTable(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version     TEXT PRIMARY KEY,
			applied_at  TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`)
	return err
}

func appliedVersions(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := make(map[string]bool)
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		applied[v] = true
	}
	return applied, rows.Err()
}

func applyOne(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op if Commit succeeded

	if _, err := tx.Exec(m.upSQL); err != nil {
		return fmt.Errorf("executing SQL: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version) VALUES ($1)`, m.version); err != nil {
		return fmt.Errorf("recording migration: %w", err)
	}

	return tx.Commit()
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(embeddedMigrations, "sql")
	if err != nil {
		return nil, err
	}

	var migrations []migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		content, err := fs.ReadFile(embeddedMigrations, "sql/"+e.Name())
		if err != nil {
			return nil, err
		}
		version := strings.TrimSuffix(e.Name(), ".up.sql")
		migrations = append(migrations, migration{
			version: version,
			name:    e.Name(),
			upSQL:   string(content),
		})
	}

	sort.Slice(migrations, func(i, j int) bool { return migrations[i].version < migrations[j].version })
	return migrations, nil
}
