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
	"seed/consultants.json":       "consultants",
	"seed/engagements.json":       "engagements",
	"seed/courses.json":           "courses",
	"seed/staffing_requests.json": "staffing_requests",
	"seed/proposals.json":         "proposals",
}

// seedIfEmpty loads the OpenAPI-derived seed data into any table that is empty.
// Idempotent: tables that already hold rows are left untouched, so writes
// survive restarts.
func seedIfEmpty(s *Store) error {
	// Resolve a staffing request id to attach orphan seed proposals to, so that
	// GET /staffing-requests/{id}/proposals returns them for a real request.
	firstRequestID := firstStaffingRequestID(s)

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
			// Seed proposals already carry their own staffing_request_id:
			// only orphan records are attached to the first request.
			if table == "proposals" && firstRequestID != "" && rec["staffing_request_id"] == nil {
				rec["staffing_request_id"] = firstRequestID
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

func firstStaffingRequestID(s *Store) string {
	requests, err := s.list("staffing_requests")
	if err == nil && len(requests) > 0 {
		if id, ok := requests[0]["staffing_request_id"].(string); ok {
			return id
		}
	}
	// staffing_requests may not be seeded yet when proposals load first; the map
	// iteration order is non-deterministic, so read straight from the seed file.
	raw, err := seedFS.ReadFile("seed/staffing_requests.json")
	if err != nil {
		return ""
	}
	var recs []map[string]interface{}
	if json.Unmarshal(raw, &recs) == nil && len(recs) > 0 {
		if id, ok := recs[0]["staffing_request_id"].(string); ok {
			return id
		}
	}
	return ""
}
