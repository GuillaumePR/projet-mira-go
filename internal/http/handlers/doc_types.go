package handlers

import "notes-api/internal/core"

// Ce fichier ne contient que des types "miroir" de l'enveloppe JSON
// générique (envelope/errorBody), utiles uniquement pour que l'outil
// swaggo/swag (annotations @Success/@Failure dans notes.go) génère un
// schéma OpenAPI précis. Ils ne sont jamais utilisés à l'exécution.

// noteEnvelopeDoc documente l'enveloppe renvoyée pour une note unique.
type noteEnvelopeDoc struct {
	Data core.Note `json:"data"`
}

// noteListEnvelopeDoc documente l'enveloppe renvoyée pour une liste de
// notes paginée.
type noteListEnvelopeDoc struct {
	Data []core.Note `json:"data"`
	Meta metaDoc     `json:"meta"`
}

type metaDoc struct {
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

// errorBodyDoc documente l'enveloppe d'erreur.
type errorBodyDoc struct {
	Error errorPayloadDoc `json:"error"`
}

type errorPayloadDoc struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}
