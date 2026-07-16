package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"notes-api/internal/core"
	"notes-api/internal/http/middleware"
)

// envelope est l'enveloppe JSON stable renvoyée par tous les endpoints
// en cas de succès.
type envelope struct {
	Data any   `json:"data"`
	Meta *meta `json:"meta,omitempty"`
}

// meta transporte les informations de pagination.
type meta struct {
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

// errorBody est l'enveloppe JSON stable renvoyée par tous les endpoints
// en cas d'erreur.
type errorBody struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// Codes d'erreur stables exposés aux clients de l'API. Ils sont
// documentés dans le README et ne doivent pas changer de valeur une
// fois publiés.
const (
	CodeValidation     = "validation_error"
	CodeNotFound       = "not_found"
	CodeBadRequest     = "bad_request"
	CodeInternal       = "internal_error"
	CodeMethodNotAllow = "method_not_allowed"
)

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("failed to encode JSON response", "error", err)
	}
}

func writeData(w http.ResponseWriter, status int, data any) {
	writeJSON(w, status, envelope{Data: data})
}

func writeList(w http.ResponseWriter, data any, total, limit, offset int) {
	writeJSON(w, http.StatusOK, envelope{
		Data: data,
		Meta: &meta{Total: total, Limit: limit, Offset: offset},
	})
}

func writeError(w http.ResponseWriter, status int, code, message string, details any) {
	writeJSON(w, status, errorBody{Error: errorPayload{
		Code:    code,
		Message: message,
		Details: details,
	}})
}

// writeDomainError traduit une erreur de la couche core/store en réponse
// HTTP appropriée (404, 400, 500...).
func writeDomainError(r *http.Request, w http.ResponseWriter, err error) {
	var valErrs core.ValidationErrors

	switch {
	case errors.Is(err, core.ErrNotFound):
		writeError(w, http.StatusNotFound, CodeNotFound, "la ressource demandée n'existe pas", nil)
	case errors.As(err, &valErrs):
		writeError(w, http.StatusBadRequest, CodeValidation, "le payload envoyé est invalide", valErrs)
	default:
		slog.Error("unexpected error", "error", err, "request_id", middleware.RequestIDFromContext(r.Context()))
		writeError(w, http.StatusInternalServerError, CodeInternal, "une erreur interne est survenue", nil)
	}
}
