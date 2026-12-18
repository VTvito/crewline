package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// entityIDField maps each table to the JSON field that holds its primary id.
// The table names are a fixed allow-list, so building SQL with them via
// fmt.Sprintf is safe (no user input reaches the table name).
var entityIDField = map[string]string{
	"consultants":       "consultant_id",
	"engagements":       "engagement_id",
	"courses":           "course_id",
	"staffing_requests": "staffing_request_id",
	"proposals":         "proposal_id",
	"enrollments":       "enrollment_id",
}

// Store is a tiny durable JSON document store over SQLite (one row per entity,
// full object kept as a JSON blob). Reads load + filter in Go; this keeps the
// schema trivial while giving real persistence for writes.
type Store struct {
	db *sql.DB
	mu sync.Mutex // serialises writes (SQLite single-writer)
}

func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// One connection avoids "database is locked" without needing WAL tuning;
	// fine for a POC-scale workload.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	for table := range entityIDField {
		stmt := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id TEXT PRIMARY KEY, data TEXT NOT NULL)`, table)
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate %s: %w", table, err)
		}
	}
	// Idempotency records: one row per Idempotency-Key seen on a POST/PUT,
	// holding the response that was produced so a retry can replay it.
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS idempotency (
		key TEXT PRIMARY KEY,
		status INTEGER NOT NULL,
		body TEXT NOT NULL,
		created_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("migrate idempotency: %w", err)
	}
	return nil
}

// getIdempotent returns the stored response for an Idempotency-Key.
func (s *Store) getIdempotent(key string) (status int, body string, found bool, err error) {
	err = s.db.QueryRow(`SELECT status, body FROM idempotency WHERE key = ?`, key).Scan(&status, &body)
	if err == sql.ErrNoRows {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	return status, body, true, nil
}

// putIdempotent records the response produced for an Idempotency-Key. The
// first writer wins: a concurrent duplicate does not overwrite the row.
func (s *Store) putIdempotent(key string, status int, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO idempotency (key, status, body, created_at) VALUES (?, ?, ?, ?) ON CONFLICT(key) DO NOTHING`,
		key, status, body, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) count(table string) (int, error) {
	var n int
	err := s.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s`, table)).Scan(&n)
	return n, err
}

// list returns every row of a table as parsed JSON objects.
func (s *Store) list(table string) ([]map[string]interface{}, error) {
	rows, err := s.db.Query(fmt.Sprintf(`SELECT data FROM %s`, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []map[string]interface{}{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var obj map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			return nil, err
		}
		out = append(out, obj)
	}
	return out, rows.Err()
}

// ids returns every primary id stored in a table.
func (s *Store) ids(table string) ([]string, error) {
	rows, err := s.db.Query(fmt.Sprintf(`SELECT id FROM %s`, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// get returns a single entity by id.
func (s *Store) get(table, id string) (map[string]interface{}, bool, error) {
	var raw string
	err := s.db.QueryRow(fmt.Sprintf(`SELECT data FROM %s WHERE id = ?`, table), id).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return nil, false, err
	}
	return obj, true, nil
}

// put upserts an entity, deriving its id from the table's id field.
func (s *Store) put(table string, obj map[string]interface{}) (string, error) {
	idField := entityIDField[table]
	id, _ := obj[idField].(string)
	if id == "" {
		return "", fmt.Errorf("entity missing id field %q", idField)
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.Exec(
		fmt.Sprintf(`INSERT INTO %s (id, data) VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET data = excluded.data`, table),
		id, string(raw),
	)
	return id, err
}
