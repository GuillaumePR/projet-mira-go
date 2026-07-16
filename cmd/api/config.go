package main

import (
	"os"
	"strconv"
	"time"
)

// config regroupe tous les paramètres ajustables via variables
// d'environnement, avec des valeurs par défaut raisonnables pour un
// usage local/développement.
type config struct {
	Addr string

	// StoreDriver vaut "postgres" (défaut, production) ou "memory"
	// (dépannage/démo rapide sans base — l'énoncé du TP demande
	// PostgreSQL, ce mode existe uniquement pour ne jamais bloquer un
	// développeur qui n'a pas encore de base sous la main).
	StoreDriver string
	DatabaseURL string

	EnrichmentWorkers   int
	EnrichmentQueueSize int
	EnrichmentTimeout   time.Duration
}

func loadConfig() config {
	return config{
		Addr:                envOr("API_ADDR", ":8080"),
		StoreDriver:         envOr("STORE_DRIVER", "postgres"),
		DatabaseURL:         envOr("DATABASE_URL", "postgres://notes_app:notes_app@localhost:5432/notes_db?sslmode=disable"),
		EnrichmentWorkers:   envIntOr("ENRICHMENT_WORKERS", 4),
		EnrichmentQueueSize: envIntOr("ENRICHMENT_QUEUE_SIZE", 256),
		EnrichmentTimeout:   envDurationOr("ENRICHMENT_TIMEOUT", 10*time.Second),
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func envDurationOr(key string, fallback time.Duration) time.Duration {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return fallback
	}
	return d
}
