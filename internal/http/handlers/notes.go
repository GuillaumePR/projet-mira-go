// Package handlers contient les handlers HTTP de l'API : ils décodent
// les requêtes, appellent le store, et encodent les réponses dans
// l'enveloppe JSON stable. Ils ne contiennent pas de logique métier.
package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"notes-api/internal/core"
	"notes-api/internal/enrichment"
	"notes-api/internal/store"
)

// NotesHandler regroupe les handlers relatifs aux notes.
type NotesHandler struct {
	store          store.Store
	enrichmentJobs *enrichment.Pool
}

// NewNotesHandler construit un NotesHandler adossé au store fourni.
// pool peut être nil (aucun enrichissement publié — utile pour des
// tests handler qui ne s'intéressent pas au pipeline asynchrone).
func NewNotesHandler(s store.Store, pool *enrichment.Pool) *NotesHandler {
	return &NotesHandler{store: s, enrichmentJobs: pool}
}

// publishEnrichment publie un job d'enrichissement pour noteID, sans
// bloquer la réponse HTTP. Best-effort : si le pool est absent (tests)
// ou si la queue est pleine, la note reste simplement "pending" jusqu'à
// un futur rattrapage.
func (h *NotesHandler) publishEnrichment(noteID string) {
	if h.enrichmentJobs == nil {
		return
	}
	h.enrichmentJobs.Enqueue(enrichment.Job{NoteID: noteID})
}

// Create traite POST /api/v1/notes.
//
//	@Summary		Créer une note
//	@Description	Crée une nouvelle note à partir d'un titre, d'un contenu et de tags optionnels.
//	@Tags			notes
//	@Accept			json
//	@Produce		json
//	@Param			body	body		core.CreateNoteInput	true	"Note à créer"
//	@Success		201		{object}	handlers.noteEnvelopeDoc
//	@Failure		400		{object}	handlers.errorBodyDoc
//	@Router			/api/v1/notes [post]
func (h *NotesHandler) Create(w http.ResponseWriter, r *http.Request) {
	var in core.CreateNoteInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}

	if verrs := in.Validate(); verrs.HasErrors() {
		writeDomainError(r, w, verrs)
		return
	}

	note, err := h.store.Create(r.Context(), in)
	if err != nil {
		writeDomainError(r, w, err)
		return
	}

	h.publishEnrichment(note.ID)
	writeData(w, http.StatusCreated, note)
}

// List traite GET /api/v1/notes avec pagination optionnelle
// (?limit=&offset=).
//
//	@Summary		Lister les notes
//	@Description	Liste les notes, triées par date de création décroissante, avec pagination.
//	@Tags			notes
//	@Produce		json
//	@Param			limit	query		int	false	"Nombre maximum de résultats (défaut 20, max 100)"
//	@Param			offset	query		int	false	"Décalage de départ (défaut 0)"
//	@Success		200		{object}	handlers.noteListEnvelopeDoc
//	@Failure		400		{object}	handlers.errorBodyDoc
//	@Router			/api/v1/notes [get]
func (h *NotesHandler) List(w http.ResponseWriter, r *http.Request) {
	params, err := parseListParams(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}

	notes, total, err := h.store.List(r.Context(), params)
	if err != nil {
		writeDomainError(r, w, err)
		return
	}

	writeList(w, notesOrEmptySlice(notes), total, effectiveLimit(params), params.Offset)
}

// Get traite GET /api/v1/notes/{id}.
//
//	@Summary		Récupérer une note
//	@Tags			notes
//	@Produce		json
//	@Param			id	path		string	true	"Identifiant de la note"
//	@Success		200	{object}	handlers.noteEnvelopeDoc
//	@Failure		404	{object}	handlers.errorBodyDoc
//	@Router			/api/v1/notes/{id} [get]
func (h *NotesHandler) Get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	note, err := h.store.Get(r.Context(), id)
	if err != nil {
		writeDomainError(r, w, err)
		return
	}

	writeData(w, http.StatusOK, note)
}

// Update traite PATCH /api/v1/notes/{id}.
//
//	@Summary		Mettre à jour partiellement une note
//	@Tags			notes
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string					true	"Identifiant de la note"
//	@Param			body	body		core.UpdateNoteInput	true	"Champs à modifier"
//	@Success		200		{object}	handlers.noteEnvelopeDoc
//	@Failure		400		{object}	handlers.errorBodyDoc
//	@Failure		404		{object}	handlers.errorBodyDoc
//	@Router			/api/v1/notes/{id} [patch]
func (h *NotesHandler) Update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var in core.UpdateNoteInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}

	if verrs := in.Validate(); verrs.HasErrors() {
		writeDomainError(r, w, verrs)
		return
	}

	note, err := h.store.Update(r.Context(), id, in)
	if err != nil {
		writeDomainError(r, w, err)
		return
	}

	h.publishEnrichment(note.ID)
	writeData(w, http.StatusOK, note)
}

// Delete traite DELETE /api/v1/notes/{id}.
//
//	@Summary		Supprimer une note
//	@Tags			notes
//	@Param			id	path	string	true	"Identifiant de la note"
//	@Success		204	"Suppression réussie, pas de contenu"
//	@Failure		404	{object}	handlers.errorBodyDoc
//	@Router			/api/v1/notes/{id} [delete]
func (h *NotesHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if err := h.store.Delete(r.Context(), id); err != nil {
		writeDomainError(r, w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Search traite GET /api/v1/search?q=...
//
//	@Summary		Rechercher des notes
//	@Description	Recherche hybride : full-text (français) + similarité vectorielle cosinus sur les embeddings d'enrichissement.
//	@Tags			search
//	@Produce		json
//	@Param			q		query		string	true	"Terme recherché"
//	@Param			limit	query		int		false	"Nombre maximum de résultats (défaut 20, max 100)"
//	@Param			offset	query		int		false	"Décalage de départ (défaut 0)"
//	@Success		200		{object}	handlers.noteListEnvelopeDoc
//	@Failure		400		{object}	handlers.errorBodyDoc
//	@Router			/api/v1/search [get]
func (h *NotesHandler) Search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "le paramètre 'q' est obligatoire", nil)
		return
	}

	params, err := parseListParams(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}

	notes, total, err := h.store.Search(r.Context(), q, params)
	if err != nil {
		writeDomainError(r, w, err)
		return
	}

	writeList(w, notesOrEmptySlice(notes), total, effectiveLimit(params), params.Offset)
}

// decodeJSON décode le corps JSON de la requête dans dst, en rejetant
// les champs inconnus pour détecter les payloads mal formés le plus tôt
// possible.
func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errBodyRequired
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errInvalidJSON
	}
	return nil
}

var (
	errBodyRequired = jsonErr("le corps de la requête est obligatoire")
	errInvalidJSON  = jsonErr("le corps de la requête n'est pas un JSON valide")
)

type jsonErr string

func (e jsonErr) Error() string { return string(e) }

// parseListParams lit et valide les paramètres de pagination "limit" et
// "offset" présents dans la query string.
func parseListParams(r *http.Request) (core.ListParams, error) {
	q := r.URL.Query()
	params := core.ListParams{Limit: core.DefaultLimit, Offset: 0}

	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return params, jsonErr("le paramètre 'limit' doit être un entier positif")
		}
		params.Limit = v
	}

	if raw := q.Get("offset"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return params, jsonErr("le paramètre 'offset' doit être un entier positif")
		}
		params.Offset = v
	}

	return params, nil
}

func effectiveLimit(params core.ListParams) int {
	limit := params.Limit
	if limit <= 0 {
		limit = core.DefaultLimit
	}
	if limit > core.MaxLimit {
		limit = core.MaxLimit
	}
	return limit
}

// notesOrEmptySlice garantit que la réponse JSON contient "[]" plutôt
// que "null" lorsqu'il n'y a aucun résultat.
func notesOrEmptySlice(notes []core.Note) []core.Note {
	if notes == nil {
		return []core.Note{}
	}
	return notes
}
