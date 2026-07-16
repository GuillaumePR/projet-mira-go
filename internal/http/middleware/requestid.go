// Package middleware fournit les middlewares HTTP transverses :
// request ID, logging structuré, recovery et timeout.
package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
)

type contextKey string

const requestIDKey contextKey = "request_id"

// HeaderRequestID est le header HTTP utilisé pour propager/exposer le
// request ID, en entrée comme en sortie.
const HeaderRequestID = "X-Request-ID"

// RequestID est un middleware qui garantit qu'un identifiant unique est
// associé à chaque requête : celui fourni par le client via le header
// X-Request-ID est réutilisé s'il est présent, sinon un nouvel
// identifiant est généré. Il est ensuite placé dans le contexte de la
// requête et dans le header de la réponse.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(HeaderRequestID)
		if id == "" {
			id = newRequestID()
		}

		w.Header().Set(HeaderRequestID, id)
		ctx := context.WithValue(r.Context(), requestIDKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequestIDFromContext extrait le request ID du contexte, ou renvoie une
// chaîne vide s'il est absent.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

func newRequestID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		// En cas d'échec (extrêmement improbable), on retombe sur une
		// valeur fixe plutôt que de faire planter la requête : le
		// request ID est un outil d'observabilité, pas une garantie de
		// sécurité.
		return "unknown"
	}
	return hex.EncodeToString(buf)
}
