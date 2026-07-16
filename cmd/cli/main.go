// Command notes-cli est le client en ligne de commande du projet
// "mira". Depuis le TP #4, il ne lit/écrit plus de fichier JSONL local :
// toute opération passe par l'API HTTP (/api/v1/notes), ce qui est
// l'unique façon de garantir que chaque note créée ou modifiée
// déclenche bien le pipeline d'enrichissement automatique côté serveur.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"notes-api/internal/core"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	client := newClient(envOr("NOTES_API_URL", "http://localhost:8080"))

	var err error
	switch os.Args[1] {
	case "create":
		err = cmdCreate(client, os.Args[2:])
	case "list":
		err = cmdList(client, os.Args[2:])
	case "get":
		err = cmdGet(client, os.Args[2:])
	case "update":
		err = cmdUpdate(client, os.Args[2:])
	case "delete":
		err = cmdDelete(client, os.Args[2:])
	case "search":
		err = cmdSearch(client, os.Args[2:])
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "commande inconnue: %s\n\n", os.Args[1])
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "erreur:", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprint(os.Stderr, `notes-cli — client HTTP pour l'API notes (mira)

Usage:
  notes-cli create --title <t> --content <c> [--tags a,b,c]
  notes-cli list [--limit N] [--offset N]
  notes-cli get <id>
  notes-cli update <id> [--title <t>] [--content <c>] [--tags a,b,c]
  notes-cli delete <id>
  notes-cli search <query> [--limit N] [--offset N]

Variable d'environnement :
  NOTES_API_URL   URL de base de l'API (défaut : http://localhost:8080)
`)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// --- client HTTP -----------------------------------------------------

type client struct {
	baseURL string
	http    *http.Client
}

func newClient(baseURL string) *client {
	return &client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 10 * time.Second},
	}
}

// envelope et errorBody sont des miroirs locaux des enveloppes JSON
// exposées par l'API (internal/http/handlers/response.go). On ne peut
// pas importer ce package interne (types non exportés), donc le contrat
// est reproduit ici — c'est le prix normal d'un client HTTP découplé du
// serveur.
type envelope struct {
	Data json.RawMessage `json:"data"`
	Meta *meta           `json:"meta,omitempty"`
}

type meta struct {
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details any    `json:"details,omitempty"`
	} `json:"error"`
}

// do exécute une requête HTTP JSON et décode soit l'enveloppe de succès
// (2xx), soit l'enveloppe d'erreur (renvoyée sous forme d'erreur Go).
func (c *client) do(method, path string, body any) (envelope, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return envelope{}, fmt.Errorf("encodage du payload: %w", err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		return envelope{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return envelope{}, fmt.Errorf("requête vers %s: %w", c.baseURL, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return envelope{}, err
	}

	if resp.StatusCode == http.StatusNoContent {
		return envelope{}, nil
	}

	if resp.StatusCode >= 400 {
		var eb errorBody
		if jsonErr := json.Unmarshal(raw, &eb); jsonErr == nil && eb.Error.Code != "" {
			return envelope{}, fmt.Errorf("%s (%s) [%d]", eb.Error.Message, eb.Error.Code, resp.StatusCode)
		}
		return envelope{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
	}

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return envelope{}, fmt.Errorf("décodage de la réponse: %w", err)
	}
	return env, nil
}

// --- commandes ---------------------------------------------------------

func cmdCreate(c *client, args []string) error {
	fs := flag.NewFlagSet("create", flag.ExitOnError)
	title := fs.String("title", "", "titre de la note (obligatoire)")
	content := fs.String("content", "", "contenu de la note (obligatoire)")
	tags := fs.String("tags", "", "tags séparés par des virgules")
	if err := fs.Parse(args); err != nil {
		return err
	}

	in := core.CreateNoteInput{Title: *title, Content: *content, Tags: splitTags(*tags)}
	env, err := c.do(http.MethodPost, "/api/v1/notes", in)
	if err != nil {
		return err
	}
	return printNote(env.Data)
}

func cmdGet(c *client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: notes-cli get <id>")
	}
	env, err := c.do(http.MethodGet, "/api/v1/notes/"+args[0], nil)
	if err != nil {
		return err
	}
	return printNote(env.Data)
}

func cmdList(c *client, args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	limit := fs.Int("limit", 20, "nombre maximum de résultats")
	offset := fs.Int("offset", 0, "décalage de départ")
	if err := fs.Parse(args); err != nil {
		return err
	}

	path := fmt.Sprintf("/api/v1/notes?limit=%d&offset=%d", *limit, *offset)
	env, err := c.do(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return printNoteList(env)
}

func cmdUpdate(c *client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: notes-cli update <id> [--title ...] [--content ...] [--tags ...]")
	}
	id := args[0]

	fs := flag.NewFlagSet("update", flag.ExitOnError)
	title := fs.String("title", "", "nouveau titre")
	content := fs.String("content", "", "nouveau contenu")
	tags := fs.String("tags", "", "nouveaux tags séparés par des virgules (remplace la liste existante)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	in := core.UpdateNoteInput{}
	if *title != "" {
		in.Title = title
	}
	if *content != "" {
		in.Content = content
	}
	if *tags != "" {
		t := splitTags(*tags)
		in.Tags = &t
	}

	env, err := c.do(http.MethodPatch, "/api/v1/notes/"+id, in)
	if err != nil {
		return err
	}
	return printNote(env.Data)
}

func cmdDelete(c *client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: notes-cli delete <id>")
	}
	if _, err := c.do(http.MethodDelete, "/api/v1/notes/"+args[0], nil); err != nil {
		return err
	}
	fmt.Println("note supprimée:", args[0])
	return nil
}

func cmdSearch(c *client, args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	limit := fs.Int("limit", 20, "nombre maximum de résultats")
	offset := fs.Int("offset", 0, "décalage de départ")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: notes-cli search <query> [--limit N] [--offset N]")
	}
	query := strings.Join(fs.Args(), " ")

	path := fmt.Sprintf("/api/v1/search?q=%s&limit=%d&offset=%d", urlQueryEscape(query), *limit, *offset)
	env, err := c.do(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return printNoteList(env)
}

// --- affichage ---------------------------------------------------------

func printNote(raw json.RawMessage) error {
	var n core.Note
	if err := json.Unmarshal(raw, &n); err != nil {
		return err
	}
	fmt.Printf("id:                 %s\n", n.ID)
	fmt.Printf("title:              %s\n", n.Title)
	fmt.Printf("content:            %s\n", n.Content)
	fmt.Printf("tags:               %s\n", strings.Join(n.Tags, ", "))
	fmt.Printf("enrichment_status:  %s\n", n.EnrichmentStatus)
	if n.Summary != nil {
		fmt.Printf("summary:            %s\n", *n.Summary)
	}
	if n.Score != nil {
		fmt.Printf("score:              %.3f\n", *n.Score)
	}
	if n.EnrichmentError != nil {
		fmt.Printf("enrichment_error:   %s\n", *n.EnrichmentError)
	}
	fmt.Printf("created_at:         %s\n", n.CreatedAt.Format(time.RFC3339))
	fmt.Printf("updated_at:         %s\n", n.UpdatedAt.Format(time.RFC3339))
	return nil
}

func printNoteList(env envelope) error {
	var notes []core.Note
	if err := json.Unmarshal(env.Data, &notes); err != nil {
		return err
	}

	if len(notes) == 0 {
		fmt.Println("(aucune note)")
		return nil
	}

	for _, n := range notes {
		title := n.Title
		if len(title) > 40 {
			title = title[:37] + "..."
		}
		fmt.Printf("%-18s  [%-7s]  %-40s  tags: %s\n", n.ID, n.EnrichmentStatus, title, strings.Join(n.Tags, ","))
	}

	if env.Meta != nil {
		fmt.Printf("\n%d résultat(s) au total (limit=%d, offset=%d)\n", env.Meta.Total, env.Meta.Limit, env.Meta.Offset)
	}
	return nil
}

func splitTags(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	tags := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			tags = append(tags, p)
		}
	}
	return tags
}

func urlQueryEscape(s string) string {
	// Évite d'importer net/url juste pour QueryEscape : cette fonction
	// couvre le besoin réel de la CLI (échapper les espaces et les
	// octets non-ASCII, par ex. les accents, dans un terme de recherche).
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ':
			b.WriteString("%20")
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
