// Package http assemble le mux, les middlewares et les handlers en un
// unique http.Handler prêt à être servi.
package http

import (
	"log/slog"
	"net/http"
	"time"

	"notes-api/internal/enrichment"
	"notes-api/internal/http/handlers"
	"notes-api/internal/http/middleware"
	"notes-api/internal/store"
)

// RequestTimeout est la durée maximale accordée au traitement d'une
// requête avant de renvoyer un 503.
const RequestTimeout = 5 * time.Second

// NewRouter construit le http.Handler racine de l'API, routes et
// middlewares inclus. pool peut être nil : dans ce cas, aucun job
// d'enrichissement n'est publié (utile pour des tests handler qui ne
// s'intéressent pas au pipeline asynchrone).
func NewRouter(s store.Store, pool *enrichment.Pool, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	notes := handlers.NewNotesHandler(s, pool)

	mux.HandleFunc("GET /healthz", handlers.Health)

	mux.HandleFunc("POST /api/v1/notes", notes.Create)
	mux.HandleFunc("GET /api/v1/notes", notes.List)
	mux.HandleFunc("GET /api/v1/notes/{id}", notes.Get)
	mux.HandleFunc("PATCH /api/v1/notes/{id}", notes.Update)
	mux.HandleFunc("DELETE /api/v1/notes/{id}", notes.Delete)

	mux.HandleFunc("GET /api/v1/search", notes.Search)

	// Ordre des middlewares (du plus externe au plus interne) :
	//   RequestID -> Recovery -> Logging -> Timeout -> mux
	// RequestID doit être le plus externe pour que Recovery et Logging
	// aient accès à l'identifiant dans leurs propres logs. Recovery
	// englobe Logging et Timeout pour intercepter un panic où qu'il
	// survienne. Timeout est le plus proche du mux car lui seul doit
	// borner le traitement de la requête métier.
	var handler http.Handler = mux
	handler = middleware.Timeout(RequestTimeout)(handler)
	handler = middleware.Logging(logger)(handler)
	handler = middleware.Recovery(logger)(handler)
	handler = middleware.RequestID(handler)

	return handler
}
