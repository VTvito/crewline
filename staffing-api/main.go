// staffing-api is the Crewline stateful REST service that implements the
// staffing OpenAPI contracts (consultants, engagements, courses, staffing
// requests) over a durable SQLite store. It replaces the former stateless mock
// so that write operations (create/update) actually persist and subsequent
// reads reflect them.
//
// Data is seeded once from the OpenAPI examples (see seed/*.json) into an empty
// DB; thereafter the DB file (STAFFING_DB_PATH, on a Docker volume) is the
// source of truth and survives restarts.
//
// Every POST/PUT honours the Idempotency-Key header: a repeated key replays the
// stored response instead of performing a second write (see handlers.go).
package main

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
)

func getenvDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	dbPath := getenvDefault("STAFFING_DB_PATH", "data/staffing.db")
	addr := ":" + getenvDefault("STAFFING_API_PORT", "8080")

	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("cannot create data dir %s: %v", dir, err)
		}
	}

	store, err := OpenStore(dbPath)
	if err != nil {
		log.Fatalf("cannot open store at %s: %v", dbPath, err)
	}
	defer store.Close()

	if err := seedIfEmpty(store); err != nil {
		log.Fatalf("seeding failed: %v", err)
	}

	api := NewAPI(store)
	log.Printf("🚀 staffing-api listening on %s (db: %s)", addr, dbPath)
	if err := http.ListenAndServe(addr, api.Routes()); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
