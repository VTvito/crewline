package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"log"
)

//go:embed seed/*.json
var seedFS embed.FS

// seedFiles maps each embedded seed file to its target table.
var seedFiles = map[string]string{
	"seed/employees.json":     "employees",
	"seed/tenders.json":       "tenders",
	"seed/courses.json":       "courses",
	"seed/job_positions.json": "job_positions",
	"seed/candidatures.json":  "candidatures",
}

// seedIfEmpty loads the OpenAPI-derived seed data into any table that is empty.
// Idempotent: tables that already hold rows are left untouched, so writes
// survive restarts.
func seedIfEmpty(s *Store) error {
	// Resolve a job position id to attach the seed candidatures to, so that
	// GET /job-positions/{id}/candidature returns them for a real position.
	firstJobID := firstJobPositionID(s)

	for file, table := range seedFiles {
		n, err := s.count(table)
		if err != nil {
			return err
		}
		if n > 0 {
			log.Printf("seed: %s already has %d rows, skipping", table, n)
			continue
		}

		raw, err := seedFS.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read seed %s: %w", file, err)
		}
		var records []map[string]interface{}
		if err := json.Unmarshal(raw, &records); err != nil {
			return fmt.Errorf("parse seed %s: %w", file, err)
		}

		loaded := 0
		for _, rec := range records {
			// Seed candidature already carry their own id_job_position:
			// only orphan records are attached to the first position.
			if table == "candidatures" && firstJobID != "" && rec["id_job_position"] == nil {
				rec["id_job_position"] = firstJobID
			}
			if _, err := s.put(table, rec); err != nil {
				return fmt.Errorf("insert into %s: %w", table, err)
			}
			loaded++
		}
		log.Printf("seed: loaded %d rows into %s", loaded, table)
	}
	return nil
}

func firstJobPositionID(s *Store) string {
	jobs, err := s.list("job_positions")
	if err == nil && len(jobs) > 0 {
		if id, ok := jobs[0]["id_job_position"].(string); ok {
			return id
		}
	}
	// job_positions may not be seeded yet when candidatures load first; the map
	// iteration order is non-deterministic, so read straight from the seed file.
	raw, err := seedFS.ReadFile("seed/job_positions.json")
	if err != nil {
		return ""
	}
	var recs []map[string]interface{}
	if json.Unmarshal(raw, &recs) == nil && len(recs) > 0 {
		if id, ok := recs[0]["id_job_position"].(string); ok {
			return id
		}
	}
	return ""
}
