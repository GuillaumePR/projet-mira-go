//go:build integration

// Ces tests tournent contre une vraie instance PostgreSQL (+ pgvector).
// Ils sont isolés derrière le build tag "integration" pour ne jamais
// s'exécuter avec un simple `go test ./...` (qui doit rester utilisable
// sans base de données). Pour les lancer :
//
//	createdb notes_db_test
//	psql notes_db_test -c "CREATE EXTENSION vector;"
//	DATABASE_URL="postgres://user:pass@localhost/notes_db_test?sslmode=disable" \
//	  go test -tags=integration ./internal/store/postgres/...
package postgres_test

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"testing"

	_ "github.com/lib/pq"

	"notes-api/internal/core"
	"notes-api/internal/migrate"
	"notes-api/internal/store/postgres"
)

func testStore(t *testing.T) (*postgres.Store, func()) {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL non défini, test d'intégration ignoré")
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if err := db.Ping(); err != nil {
		t.Fatalf("db.Ping: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := migrate.Run(db, logger); err != nil {
		t.Fatalf("migrate.Run: %v", err)
	}

	// Table vierge pour chaque test.
	if _, err := db.Exec(`TRUNCATE notes CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	fakeEmbed := func(text string, dims int) []float32 {
		v := make([]float32, dims)
		v[0] = 1
		return v
	}

	s := postgres.New(db, fakeEmbed)
	return s, func() { db.Close() }
}

func TestPostgresStore_CreateGetUpdateDelete(t *testing.T) {
	s, cleanup := testStore(t)
	defer cleanup()
	ctx := context.Background()

	created, err := s.Create(ctx, core.CreateNoteInput{
		Title: "Titre", Content: "Contenu de test", Tags: []string{"a", "b"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected non-empty ID")
	}
	if created.EnrichmentStatus != core.EnrichmentPending {
		t.Errorf("expected status pending, got %s", created.EnrichmentStatus)
	}

	got, err := s.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "Titre" || len(got.Tags) != 2 {
		t.Errorf("unexpected note after Get: %+v", got)
	}

	newTitle := "Titre modifié"
	updated, err := s.Update(ctx, created.ID, core.UpdateNoteInput{Title: &newTitle})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Title != newTitle {
		t.Errorf("expected updated title, got %q", updated.Title)
	}
	if updated.Content != "Contenu de test" {
		t.Errorf("expected content unchanged, got %q", updated.Content)
	}

	if err := s.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, created.ID); err != core.ErrNotFound {
		t.Errorf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestPostgresStore_GetNotFound(t *testing.T) {
	s, cleanup := testStore(t)
	defer cleanup()

	_, err := s.Get(context.Background(), "does-not-exist")
	if err != core.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestPostgresStore_SaveEnrichmentMergesTags(t *testing.T) {
	s, cleanup := testStore(t)
	defer cleanup()
	ctx := context.Background()

	created, err := s.Create(ctx, core.CreateNoteInput{
		Title: "T", Content: "C", Tags: []string{"user-tag"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	err = s.SaveEnrichment(ctx, created.ID, core.EnrichmentResult{
		AutoTags:  []string{"auto-tag"},
		Summary:   "résumé",
		Score:     0.5,
		Embedding: make([]float32, core.EmbeddingDims),
		Model:     "test-model",
	})
	if err != nil {
		t.Fatalf("SaveEnrichment: %v", err)
	}

	got, err := s.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.EnrichmentStatus != core.EnrichmentDone {
		t.Errorf("expected status done, got %s", got.EnrichmentStatus)
	}
	if got.Summary == nil || *got.Summary != "résumé" {
		t.Errorf("expected summary to be set, got %+v", got.Summary)
	}

	hasUser, hasAuto := false, false
	for _, tag := range got.Tags {
		if tag == "user-tag" {
			hasUser = true
		}
		if tag == "auto-tag" {
			hasAuto = true
		}
	}
	if !hasUser || !hasAuto {
		t.Errorf("expected both user and auto tags to be present, got %v", got.Tags)
	}
}

func TestPostgresStore_SearchFullText(t *testing.T) {
	s, cleanup := testStore(t)
	defer cleanup()
	ctx := context.Background()

	if _, err := s.Create(ctx, core.CreateNoteInput{Title: "Kubernetes", Content: "Déploiement Kubernetes en production"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.Create(ctx, core.CreateNoteInput{Title: "Cuisine", Content: "Recette de tarte aux pommes"}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	notes, total, err := s.Search(ctx, "kubernetes", core.ListParams{Limit: 20})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if total != 1 || len(notes) != 1 {
		t.Fatalf("expected exactly 1 match, got total=%d len=%d", total, len(notes))
	}
	if notes[0].Title != "Kubernetes" {
		t.Errorf("expected match on Kubernetes note, got %q", notes[0].Title)
	}
}

func TestPostgresStore_MarkEnrichmentFailed(t *testing.T) {
	s, cleanup := testStore(t)
	defer cleanup()
	ctx := context.Background()

	created, err := s.Create(ctx, core.CreateNoteInput{Title: "T", Content: "C"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := s.MarkEnrichmentFailed(ctx, created.ID, "boom"); err != nil {
		t.Fatalf("MarkEnrichmentFailed: %v", err)
	}

	got, err := s.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.EnrichmentStatus != core.EnrichmentFailed {
		t.Errorf("expected status failed, got %s", got.EnrichmentStatus)
	}
	if got.EnrichmentError == nil || *got.EnrichmentError != "boom" {
		t.Errorf("expected enrichment_error to be set, got %+v", got.EnrichmentError)
	}
}
