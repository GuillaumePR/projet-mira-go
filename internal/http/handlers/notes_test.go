package handlers_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	apihttp "notes-api/internal/http"
	"notes-api/internal/store"
)

// newTestServer construit un routeur complet (middlewares + handlers)
// adossé à un store en mémoire vide, prêt pour les tests.
func newTestServer() http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError + 1}))
	s := store.NewMemoryStore()
	return apihttp.NewRouter(s, nil, logger)
}

type apiEnvelope struct {
	Data json.RawMessage `json:"data"`
}

type apiErrorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// TestCreateNote_Success vérifie qu'un payload valide produit un 201
// avec une note correctement renseignée dans l'enveloppe "data".
func TestCreateNote_Success(t *testing.T) {
	srv := newTestServer()

	body := `{"title":"Ma note","content":"Contenu de test","tags":["go","tp"]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notes", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d (body: %s)", http.StatusCreated, rec.Code, rec.Body.String())
	}

	var env apiEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}

	var note struct {
		ID      string   `json:"id"`
		Title   string   `json:"title"`
		Content string   `json:"content"`
		Tags    []string `json:"tags"`
	}
	if err := json.Unmarshal(env.Data, &note); err != nil {
		t.Fatalf("failed to decode note data: %v", err)
	}

	if note.ID == "" {
		t.Error("expected a non-empty note ID")
	}
	if note.Title != "Ma note" {
		t.Errorf("expected title %q, got %q", "Ma note", note.Title)
	}
	if note.Content != "Contenu de test" {
		t.Errorf("expected content %q, got %q", "Contenu de test", note.Content)
	}
}

// TestCreateNote_ValidationError vérifie qu'un payload invalide (titre
// manquant) produit un 400 avec le code d'erreur "validation_error".
func TestCreateNote_ValidationError(t *testing.T) {
	srv := newTestServer()

	body := `{"content":"Contenu sans titre"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notes", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d (body: %s)", http.StatusBadRequest, rec.Code, rec.Body.String())
	}

	var errBody apiErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("failed to decode error body: %v", err)
	}
	if errBody.Error.Code != "validation_error" {
		t.Errorf("expected error code %q, got %q", "validation_error", errBody.Error.Code)
	}
}

// TestCreateNote_MalformedJSON vérifie qu'un corps JSON invalide produit
// un 400 (bad_request), sans faire planter le serveur.
func TestCreateNote_MalformedJSON(t *testing.T) {
	srv := newTestServer()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notes", bytes.NewBufferString(`{not json`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d (body: %s)", http.StatusBadRequest, rec.Code, rec.Body.String())
	}
}

// TestGetNote_NotFound vérifie qu'une note inexistante produit un 404
// avec le code d'erreur "not_found".
func TestGetNote_NotFound(t *testing.T) {
	srv := newTestServer()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/notes/does-not-exist", nil)
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d (body: %s)", http.StatusNotFound, rec.Code, rec.Body.String())
	}

	var errBody apiErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("failed to decode error body: %v", err)
	}
	if errBody.Error.Code != "not_found" {
		t.Errorf("expected error code %q, got %q", "not_found", errBody.Error.Code)
	}
}

// TestGetNote_AfterCreate vérifie le chemin heureux complet :
// création puis lecture de la même note.
func TestGetNote_AfterCreate(t *testing.T) {
	srv := newTestServer()

	createBody := `{"title":"Note à relire","content":"contenu"}`
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes", bytes.NewBufferString(createBody))
	createRec := httptest.NewRecorder()
	srv.ServeHTTP(createRec, createReq)

	var env apiEnvelope
	if err := json.Unmarshal(createRec.Body.Bytes(), &env); err != nil {
		t.Fatalf("failed to decode create response: %v", err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(env.Data, &created); err != nil {
		t.Fatalf("failed to decode created note: %v", err)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/"+created.ID, nil)
	getRec := httptest.NewRecorder()
	srv.ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d (body: %s)", http.StatusOK, getRec.Code, getRec.Body.String())
	}
}
