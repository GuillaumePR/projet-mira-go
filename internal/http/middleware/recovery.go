package middleware

import (
	"log/slog"
	"net/http"
	"runtime/debug"
)

// Recovery est un middleware qui intercepte les panics survenant dans les
// handlers, les journalise avec leur stack trace, et renvoie une
// réponse 500 propre plutôt que de faire crasher le serveur.
func Recovery(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("panic recovered",
						slog.String("request_id", RequestIDFromContext(r.Context())),
						slog.Any("panic", rec),
						slog.String("stack", string(debug.Stack())),
					)
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"error":{"code":"internal_error","message":"une erreur interne est survenue"}}`))
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
