package middleware

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Timeout borne la durée de traitement de chaque requête. Si le
// contexte expire avant que le handler n'ait écrit de réponse, un 503
// avec une enveloppe JSON d'erreur est renvoyé au client.
func Timeout(d time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()

			done := make(chan struct{})
			tw := &timeoutWriter{ResponseWriter: w}

			go func() {
				defer close(done)
				next.ServeHTTP(tw, r.WithContext(ctx))
			}()

			select {
			case <-done:
				return
			case <-ctx.Done():
				tw.mu.Lock()
				defer tw.mu.Unlock()
				if !tw.wroteHeader {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":{"code":"timeout","message":"le traitement de la requête a dépassé le délai autorisé"}}`))
					tw.wroteHeader = true
				}
			}
		})
	}
}

// timeoutWriter protège l'accès concurrent au ResponseWriter entre la
// goroutine du handler et celle qui surveille le timeout.
type timeoutWriter struct {
	http.ResponseWriter
	mu          sync.Mutex
	wroteHeader bool
}

func (tw *timeoutWriter) WriteHeader(status int) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.wroteHeader {
		return
	}
	tw.wroteHeader = true
	tw.ResponseWriter.WriteHeader(status)
}

func (tw *timeoutWriter) Write(b []byte) (int, error) {
	tw.mu.Lock()
	if !tw.wroteHeader {
		tw.wroteHeader = true
		tw.mu.Unlock()
		tw.ResponseWriter.WriteHeader(http.StatusOK)
	} else {
		tw.mu.Unlock()
	}
	return tw.ResponseWriter.Write(b)
}
