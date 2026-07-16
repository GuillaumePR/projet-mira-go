// Command api démarre le serveur HTTP de l'API notes (fil rouge).
//
//	@title			API Notes — Projet fil rouge
//	@version		2.0
//	@description	API de gestion de notes (CRUD + recherche hybride), stockage PostgreSQL + enrichissement asynchrone.
//	@BasePath		/
//
// Génération de la spec : `swag init -g cmd/api/main.go -o api/generated`
// (nécessite un accès réseau complet à golang.org/x/... ; voir README).
package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/lib/pq"

	"notes-api/internal/enrichment"
	apihttp "notes-api/internal/http"
	"notes-api/internal/migrate"
	"notes-api/internal/store"
	"notes-api/internal/store/postgres"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfg := loadConfig()

	s, closeStore, err := buildStore(cfg, logger)
	if err != nil {
		logger.Error("failed to initialize store", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer closeStore()

	// Pool d'enrichissement : un channel borné (ENRICHMENT_QUEUE_SIZE)
	// consommé par un nombre fixe de workers (ENRICHMENT_WORKERS).
	// POST/PATCH y publient un job après écriture réussie en base ;
	// l'API répond sans attendre le traitement du job (voir
	// internal/http/handlers/notes.go et internal/enrichment/pool.go).
	poolCtx, cancelPool := context.WithCancel(context.Background())
	pool := enrichment.NewPool(s, enrichment.NewMockAnalyzer(), cfg.EnrichmentQueueSize, cfg.EnrichmentTimeout, logger)
	pool.Start(poolCtx, cfg.EnrichmentWorkers)
	logger.Info("enrichment pool started",
		slog.Int("workers", cfg.EnrichmentWorkers),
		slog.Int("queue_size", cfg.EnrichmentQueueSize),
		slog.Duration("timeout", cfg.EnrichmentTimeout),
	)

	handler := apihttp.NewRouter(s, pool, logger)

	srv := &http.Server{
		Addr:         cfg.Addr,
		Handler:      handler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		logger.Info("server starting", slog.String("addr", cfg.Addr), slog.String("store_driver", cfg.StoreDriver))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
	}()

	// Arrêt propre sur SIGINT/SIGTERM : on laisse aux requêtes HTTP en
	// cours jusqu'à 10 secondes pour se terminer, puis on arrête le
	// pool d'enrichissement (les workers finissent leur job courant).
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	logger.Info("server shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", slog.String("error", err.Error()))
	}

	cancelPool()
	pool.Stop()

	logger.Info("server stopped")
}

// buildStore construit le store applicatif selon cfg.StoreDriver et
// renvoie une fonction de fermeture à appeler au shutdown.
func buildStore(cfg config, logger *slog.Logger) (store.Store, func(), error) {
	switch cfg.StoreDriver {
	case "memory":
		logger.Warn("STORE_DRIVER=memory: stockage non persistant, réservé au dépannage/démo (le TP attend PostgreSQL)")
		return store.NewMemoryStore(), func() {}, nil

	case "postgres", "":
		db, err := sql.Open("postgres", cfg.DatabaseURL)
		if err != nil {
			return nil, nil, err
		}
		db.SetMaxOpenConns(20)
		db.SetMaxIdleConns(10)
		db.SetConnMaxLifetime(30 * time.Minute)

		pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.PingContext(pingCtx); err != nil {
			db.Close()
			return nil, nil, err
		}

		logger.Info("running database migrations")
		if err := migrate.Run(db, logger); err != nil {
			db.Close()
			return nil, nil, err
		}

		pgStore := postgres.New(db, enrichment.Embedding)
		return pgStore, func() { db.Close() }, nil

	default:
		return nil, nil, errors.New("unknown STORE_DRIVER: " + cfg.StoreDriver + " (expected \"postgres\" or \"memory\")")
	}
}
