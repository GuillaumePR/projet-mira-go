package enrichment

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"notes-api/internal/core"
	"notes-api/internal/store"
)

// Job décrit un travail d'enrichissement à effectuer pour une note.
type Job struct {
	NoteID string
}

// Pool est un pool de workers bornés consommant des jobs d'enrichissement
// depuis un channel interne (buffer borné : "channel + workers bornés").
// Publier une note via l'API (POST/PATCH) place un Job dans ce channel ;
// l'API répond immédiatement sans attendre le traitement du job.
type Pool struct {
	jobs     chan Job
	store    store.Store
	analyzer Analyzer
	timeout  time.Duration
	logger   *slog.Logger

	wg       sync.WaitGroup
	stopOnce sync.Once
}

// NewPool construit un pool prêt à démarrer.
//
//   - workers   : nombre de goroutines consommant le channel en parallèle.
//   - queueSize : capacité du buffer du channel (bornée : au-delà, Enqueue
//     refuse le job plutôt que de bloquer indéfiniment l'appelant HTTP).
//   - timeout   : délai maximum accordé au traitement d'un job (context).
func NewPool(s store.Store, analyzer Analyzer, queueSize int, timeout time.Duration, logger *slog.Logger) *Pool {
	if queueSize < 1 {
		queueSize = 1
	}
	return &Pool{
		jobs:     make(chan Job, queueSize),
		store:    s,
		analyzer: analyzer,
		timeout:  timeout,
		logger:   logger,
	}
}

// Start démarre les goroutines workers. Elles s'arrêtent quand le
// channel jobs est fermé (voir Stop) ou quand ctx est annulé.
func (p *Pool) Start(ctx context.Context, workers int) {
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		p.wg.Add(1)
		go p.worker(ctx, i)
	}
}

// Enqueue publie un job d'enrichissement dans le channel interne, sans
// bloquer : si le buffer est plein, le job est rejeté et un log
// d'avertissement est émis (l'écriture de la note reste synchrone et
// rapide, l'enrichissement est un best-effort asynchrone).
func (p *Pool) Enqueue(job Job) bool {
	select {
	case p.jobs <- job:
		return true
	default:
		p.logger.Warn("enrichment queue full, dropping job", slog.String("note_id", job.NoteID))
		return false
	}
}

// Stop ferme le channel des jobs et attend que les workers en cours
// terminent leur job courant (pas de nouveaux jobs consommés après
// fermeture).
func (p *Pool) Stop() {
	p.stopOnce.Do(func() { close(p.jobs) })
	p.wg.Wait()
}

func (p *Pool) worker(ctx context.Context, id int) {
	defer p.wg.Done()

	for {
		select {
		case <-ctx.Done():
			return
		case job, ok := <-p.jobs:
			if !ok {
				return
			}
			p.process(ctx, job)
		}
	}
}

func (p *Pool) process(parent context.Context, job Job) {
	ctx, cancel := context.WithTimeout(parent, p.timeout)
	defer cancel()

	logger := p.logger.With(slog.String("note_id", job.NoteID))

	note, err := p.store.Get(ctx, job.NoteID)
	if err != nil {
		if errors.Is(err, core.ErrNotFound) {
			// La note a été supprimée entre la publication du job et son
			// traitement : rien à faire, ce n'est pas une erreur.
			logger.Debug("note deleted before enrichment ran, skipping")
			return
		}
		logger.Error("failed to load note for enrichment", slog.String("error", err.Error()))
		return
	}

	result := p.analyzer.Analyze(note.Title, note.Content)

	// Le contexte a pu expirer pendant l'analyse (peu probable pour un
	// mock en mémoire, mais indispensable si Analyzer appelle un vrai
	// service réseau) : on vérifie avant d'écrire en base.
	if ctx.Err() != nil {
		p.fail(parent, job.NoteID, "enrichment timed out", logger)
		return
	}

	if err := p.store.SaveEnrichment(ctx, job.NoteID, result); err != nil {
		logger.Error("failed to save enrichment result", slog.String("error", err.Error()))
		p.fail(parent, job.NoteID, "failed to persist enrichment result", logger)
		return
	}

	logger.Info("enrichment done", slog.Int("tags", len(result.AutoTags)), slog.Float64("score", result.Score))
}

// fail marque la note en échec. Utilise le contexte parent (et non celui,
// potentiellement déjà expiré, du job) pour laisser une chance à cette
// dernière écriture d'aboutir.
func (p *Pool) fail(parent context.Context, noteID string, reason string, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()

	if err := p.store.MarkEnrichmentFailed(ctx, noteID, reason); err != nil {
		logger.Error("failed to mark enrichment as failed", slog.String("error", err.Error()))
	}
}
