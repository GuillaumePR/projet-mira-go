package core

import (
	"errors"
	"fmt"
	"strings"
)

// Erreurs "sentinelles" du domaine. Les couches supérieures (handlers HTTP)
// s'appuient sur errors.Is / errors.As pour choisir le bon status code,
// sans avoir à connaître les détails du store ou de la validation.
var (
	// ErrNotFound est renvoyée quand une note n'existe pas.
	ErrNotFound = errors.New("note not found")
)

// ValidationError décrit une erreur de validation sur un champ précis
// du payload envoyé par le client.
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (v ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", v.Field, v.Message)
}

// ValidationErrors est une collection d'erreurs de validation. Elle permet
// de renvoyer en une seule réponse HTTP 400 la liste complète des champs
// invalides plutôt que de s'arrêter à la première erreur trouvée.
type ValidationErrors []ValidationError

func (v ValidationErrors) Error() string {
	msgs := make([]string, 0, len(v))
	for _, e := range v {
		msgs = append(msgs, e.Error())
	}
	return strings.Join(msgs, "; ")
}

// HasErrors indique si la collection contient au moins une erreur.
func (v ValidationErrors) HasErrors() bool {
	return len(v) > 0
}

// Validate vérifie un CreateNoteInput et renvoie la liste des champs invalides.
func (in CreateNoteInput) Validate() ValidationErrors {
	var errs ValidationErrors

	title := strings.TrimSpace(in.Title)
	if title == "" {
		errs = append(errs, ValidationError{Field: "title", Message: "le titre est obligatoire"})
	} else if len(title) > MaxTitleLen {
		errs = append(errs, ValidationError{Field: "title", Message: fmt.Sprintf("le titre doit faire au maximum %d caractères", MaxTitleLen)})
	}

	content := strings.TrimSpace(in.Content)
	if content == "" {
		errs = append(errs, ValidationError{Field: "content", Message: "le contenu est obligatoire"})
	} else if len(content) > MaxContentLen {
		errs = append(errs, ValidationError{Field: "content", Message: fmt.Sprintf("le contenu doit faire au maximum %d caractères", MaxContentLen)})
	}

	errs = append(errs, validateTags(in.Tags)...)

	return errs
}

// Validate vérifie un UpdateNoteInput. Seuls les champs présents
// (non-nil) sont validés, conformément à la sémantique PATCH.
func (in UpdateNoteInput) Validate() ValidationErrors {
	var errs ValidationErrors

	if in.Title == nil && in.Content == nil && in.Tags == nil {
		errs = append(errs, ValidationError{Field: "body", Message: "au moins un champ doit être fourni (title, content ou tags)"})
		return errs
	}

	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			errs = append(errs, ValidationError{Field: "title", Message: "le titre ne peut pas être vide"})
		} else if len(title) > MaxTitleLen {
			errs = append(errs, ValidationError{Field: "title", Message: fmt.Sprintf("le titre doit faire au maximum %d caractères", MaxTitleLen)})
		}
	}

	if in.Content != nil {
		content := strings.TrimSpace(*in.Content)
		if content == "" {
			errs = append(errs, ValidationError{Field: "content", Message: "le contenu ne peut pas être vide"})
		} else if len(content) > MaxContentLen {
			errs = append(errs, ValidationError{Field: "content", Message: fmt.Sprintf("le contenu doit faire au maximum %d caractères", MaxContentLen)})
		}
	}

	if in.Tags != nil {
		errs = append(errs, validateTags(*in.Tags)...)
	}

	return errs
}

func validateTags(tags []string) ValidationErrors {
	var errs ValidationErrors
	if len(tags) > MaxTagsCount {
		errs = append(errs, ValidationError{Field: "tags", Message: fmt.Sprintf("au maximum %d tags sont autorisés", MaxTagsCount)})
	}
	for i, t := range tags {
		if strings.TrimSpace(t) == "" {
			errs = append(errs, ValidationError{Field: fmt.Sprintf("tags[%d]", i), Message: "un tag ne peut pas être vide"})
			continue
		}
		if len(t) > MaxTagLen {
			errs = append(errs, ValidationError{Field: fmt.Sprintf("tags[%d]", i), Message: fmt.Sprintf("un tag doit faire au maximum %d caractères", MaxTagLen)})
		}
	}
	return errs
}
