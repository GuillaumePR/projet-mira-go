package handlers

import "net/http"

// Health traite GET /healthz — utilisé par les sondes de liveness.
func Health(w http.ResponseWriter, r *http.Request) {
	writeData(w, http.StatusOK, map[string]string{"status": "ok"})
}
