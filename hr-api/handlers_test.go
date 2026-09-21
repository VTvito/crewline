package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newTestServer opens a fresh SQLite file in a temp dir, seeds it from the
// embedded seed/*.json and serves the full handler (idempotency included).
func newTestServer(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "hr.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := seedIfEmpty(store); err != nil {
		t.Fatalf("seed: %v", err)
	}
	srv := httptest.NewServer(NewAPI(store).Routes())
	t.Cleanup(srv.Close)
	return srv, store
}

func doJSON(t *testing.T, method, url string, body interface{}, headers map[string]string) (int, http.Header, map[string]interface{}, string) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]interface{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, resp.Header, out, string(raw)
}

func items(t *testing.T, body map[string]interface{}, key string) []map[string]interface{} {
	t.Helper()
	raw, ok := body[key].([]interface{})
	if !ok {
		t.Fatalf("response has no %q array: %v", key, body)
	}
	out := make([]map[string]interface{}, 0, len(raw))
	for _, it := range raw {
		m, ok := it.(map[string]interface{})
		if !ok {
			t.Fatalf("%q item is not an object: %v", key, it)
		}
		out = append(out, m)
	}
	return out
}

func TestListEmployeesFilters(t *testing.T) {
	srv, _ := newTestServer(t)

	_, _, all, _ := doJSON(t, "GET", srv.URL+"/api/dipendenti", nil, nil)
	total := len(items(t, all, "dipendenti"))
	if total == 0 {
		t.Fatal("seed produced no employees")
	}

	// competenze: every returned employee holds (case-insensitively) the skill.
	status, _, body, _ := doJSON(t, "GET", srv.URL+"/api/dipendenti?competenze=kubernetes", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	k8s := items(t, body, "dipendenti")
	if len(k8s) == 0 || len(k8s) >= total {
		t.Fatalf("competenze filter returned %d of %d employees", len(k8s), total)
	}
	for _, e := range k8s {
		if !empHasAnySkill(e, []string{"Kubernetes"}, "") {
			t.Errorf("%v has no Kubernetes skill", e["id_dipendente"])
		}
	}
	if n, ok := body["totale"].(float64); !ok || int(n) != len(k8s) {
		t.Errorf("totale = %v, want %d", body["totale"], len(k8s))
	}

	// disponibile: true and false partition the full set.
	_, _, avail, _ := doJSON(t, "GET", srv.URL+"/api/dipendenti?disponibile=true", nil, nil)
	_, _, busy, _ := doJSON(t, "GET", srv.URL+"/api/dipendenti?disponibile=false", nil, nil)
	a, b := items(t, avail, "dipendenti"), items(t, busy, "dipendenti")
	if len(a)+len(b) != total || len(a) == 0 || len(b) == 0 {
		t.Fatalf("disponibile split %d+%d != %d", len(a), len(b), total)
	}
	for _, e := range a {
		if !empDisponibile(e) {
			t.Errorf("%v returned as available but is not", e["id_dipendente"])
		}
	}

	// Combined filters narrow further.
	_, _, both, _ := doJSON(t, "GET", srv.URL+"/api/dipendenti?competenze=Kubernetes&disponibile=true", nil, nil)
	for _, e := range items(t, both, "dipendenti") {
		if !empDisponibile(e) || !empHasAnySkill(e, []string{"Kubernetes"}, "") {
			t.Errorf("%v does not satisfy both filters", e["id_dipendente"])
		}
	}
}

func TestListJobPositionsUrgenza(t *testing.T) {
	srv, _ := newTestServer(t)
	_, _, all, _ := doJSON(t, "GET", srv.URL+"/api/job-positions", nil, nil)
	total := len(items(t, all, "job_positions"))

	_, _, body, _ := doJSON(t, "GET", srv.URL+"/api/job-positions?urgenza=alta", nil, nil)
	alta := items(t, body, "job_positions")
	if len(alta) == 0 || len(alta) >= total {
		t.Fatalf("urgenza filter returned %d of %d", len(alta), total)
	}
	for _, j := range alta {
		if j["urgenza"] != "alta" {
			t.Errorf("%v has urgenza %v", j["id_job_position"], j["urgenza"])
		}
	}
}

func TestGetByID(t *testing.T) {
	srv, _ := newTestServer(t)

	status, _, body, _ := doJSON(t, "GET", srv.URL+"/api/gare/TENDER-2026-001", nil, nil)
	if status != http.StatusOK || body["tender_id"] != "TENDER-2026-001" {
		t.Fatalf("GET tender: %d %v", status, body)
	}
	status, _, body, _ = doJSON(t, "GET", srv.URL+"/api/job-positions/JP-2026-001", nil, nil)
	if status != http.StatusOK || body["id_job_position"] != "JP-2026-001" {
		t.Fatalf("GET job position: %d %v", status, body)
	}
	status, _, body, _ = doJSON(t, "GET", srv.URL+"/api/gare/TENDER-1999-999", nil, nil)
	if status != http.StatusNotFound || body["error"] == nil {
		t.Fatalf("unknown tender: %d %v", status, body)
	}
}

// Seed candidature keep their own position (they used to be all re-attached
// to the first job position).
func TestSeedCandidaturesSpreadAcrossPositions(t *testing.T) {
	srv, _ := newTestServer(t)
	_, _, body, _ := doJSON(t, "GET", srv.URL+"/api/job-positions/JP-2026-002/candidature", nil, nil)
	cands := items(t, body, "candidature")
	if len(cands) == 0 {
		t.Fatal("JP-2026-002 has no seeded candidature")
	}
	for _, c := range cands {
		if c["id_job_position"] != "JP-2026-002" {
			t.Errorf("candidatura %v belongs to %v", c["id_candidatura"], c["id_job_position"])
		}
	}
}

func TestCreateTenderIdempotencyReplay(t *testing.T) {
	srv, store := newTestServer(t)
	before, _ := store.count("tenders")

	payload := map[string]interface{}{
		"tender_name":     "Cloud Migration Public Sector",
		"priorita":        "alta",
		"required_skills": []string{"Azure", "Terraform"},
	}
	hdr := map[string]string{"Idempotency-Key": "key-A"}

	s1, h1, b1, raw1 := doJSON(t, "POST", srv.URL+"/api/gare", payload, hdr)
	if s1 != http.StatusCreated {
		t.Fatalf("first POST: %d %s", s1, raw1)
	}
	wantID := fmt.Sprintf("TENDER-%d-", time.Now().Year())
	id1, _ := b1["tender_id"].(string)
	if !strings.HasPrefix(id1, wantID) {
		t.Errorf("new tender id %q does not have the TENDER-YYYY-NNN shape", id1)
	}
	if h1.Get("Idempotent-Replayed") != "" {
		t.Error("first request must not be marked as replayed")
	}
	if sc, ok := b1["stato_copertura"].(map[string]interface{}); !ok || sc["coperto"] != false {
		t.Errorf("new tender should start uncovered, got %v", b1["stato_copertura"])
	}

	// Same key: identical status and body, no second write.
	s2, h2, _, raw2 := doJSON(t, "POST", srv.URL+"/api/gare", payload, hdr)
	if s2 != s1 || raw2 != raw1 {
		t.Fatalf("replay differs: %d %s vs %d %s", s2, raw2, s1, raw1)
	}
	if h2.Get("Idempotent-Replayed") != "true" {
		t.Error("replayed response should carry Idempotent-Replayed: true")
	}
	if n, _ := store.count("tenders"); n != before+1 {
		t.Fatalf("tenders count %d after replay, want %d", n, before+1)
	}

	// Different key: a second record with a new id.
	s3, _, b3, raw3 := doJSON(t, "POST", srv.URL+"/api/gare", payload, map[string]string{"Idempotency-Key": "key-B"})
	if s3 != http.StatusCreated {
		t.Fatalf("second key POST: %d %s", s3, raw3)
	}
	if b3["tender_id"] == id1 {
		t.Fatalf("different key reused id %v", id1)
	}
	if n, _ := store.count("tenders"); n != before+2 {
		t.Fatalf("tenders count %d, want %d", n, before+2)
	}

	// No key at all: behaves as a plain create.
	if s, _, _, raw := doJSON(t, "POST", srv.URL+"/api/gare", payload, nil); s != http.StatusCreated {
		t.Fatalf("POST without key: %d %s", s, raw)
	}
	if n, _ := store.count("tenders"); n != before+3 {
		t.Fatalf("tenders count %d, want %d", n, before+3)
	}
}

func TestIdempotencyOnPut(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Idempotency-Key": "put-1"}
	url := srv.URL + "/api/dipendenti/EMP-12345/disponibilita"

	s1, _, _, raw1 := doJSON(t, "PUT", url, map[string]interface{}{"disponibile": false, "progetto_corrente": "P1"}, hdr)
	if s1 != http.StatusOK {
		t.Fatalf("PUT: %d %s", s1, raw1)
	}
	// Same key with a different body is NOT applied: the first response replays.
	s2, _, _, raw2 := doJSON(t, "PUT", url, map[string]interface{}{"disponibile": true, "progetto_corrente": "P2"}, hdr)
	if s2 != s1 || raw2 != raw1 {
		t.Fatalf("replay differs: %s vs %s", raw2, raw1)
	}
	_, _, emp, _ := doJSON(t, "GET", srv.URL+"/api/dipendenti/EMP-12345", nil, nil)
	disp, _ := emp["disponibilita"].(map[string]interface{})
	if disp["progetto_corrente"] != "P1" {
		t.Fatalf("second PUT was applied: %v", disp)
	}
}

func TestCreateRejectsExistingID(t *testing.T) {
	srv, _ := newTestServer(t)
	s, _, body, _ := doJSON(t, "POST", srv.URL+"/api/gare",
		map[string]interface{}{"tender_id": "TENDER-2026-001", "tender_name": "overwrite attempt"}, nil)
	if s != http.StatusConflict {
		t.Fatalf("POST with an existing id: %d %v", s, body)
	}
	_, _, t1, _ := doJSON(t, "GET", srv.URL+"/api/gare/TENDER-2026-001", nil, nil)
	if t1["tender_name"] == "overwrite attempt" {
		t.Fatal("existing tender was overwritten")
	}
}

func TestCreateCandidature(t *testing.T) {
	srv, _ := newTestServer(t)
	_, _, job, _ := doJSON(t, "GET", srv.URL+"/api/job-positions/JP-2026-003", nil, nil)
	before, _ := job["candidature_ricevute"].(float64)

	s, _, body, raw := doJSON(t, "POST", srv.URL+"/api/job-positions/JP-2026-003/candidature",
		map[string]interface{}{"nome_completo": "Test Candidate", "match_score": 80}, map[string]string{"Idempotency-Key": "cand-1"})
	if s != http.StatusCreated {
		t.Fatalf("POST candidatura: %d %s", s, raw)
	}
	if body["stato"] != "ricevuta" || body["id_job_position"] != "JP-2026-003" {
		t.Errorf("unexpected candidatura %v", body)
	}
	if id, _ := body["id_candidatura"].(string); !strings.HasPrefix(id, fmt.Sprintf("CAND-%d-", time.Now().Year())) {
		t.Errorf("id_candidatura %q has the wrong shape", id)
	}
	// Replay does not bump the counter a second time.
	doJSON(t, "POST", srv.URL+"/api/job-positions/JP-2026-003/candidature",
		map[string]interface{}{"nome_completo": "Test Candidate", "match_score": 80}, map[string]string{"Idempotency-Key": "cand-1"})
	_, _, job, _ = doJSON(t, "GET", srv.URL+"/api/job-positions/JP-2026-003", nil, nil)
	if after, _ := job["candidature_ricevute"].(float64); after != before+1 {
		t.Errorf("candidature_ricevute %v, want %v", after, before+1)
	}

	s, _, _, _ = doJSON(t, "POST", srv.URL+"/api/job-positions/JP-1999-999/candidature",
		map[string]interface{}{"nome_completo": "X"}, nil)
	if s != http.StatusNotFound {
		t.Errorf("candidatura on unknown position: %d, want 404", s)
	}
}

func TestNextIDSequence(t *testing.T) {
	_, store := newTestServer(t)
	a := NewAPI(store)
	now := time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC)
	id, err := a.nextID("tenders", now)
	if err != nil {
		t.Fatal(err)
	}
	if id != "TENDER-2026-016" {
		t.Errorf("next tender id = %s, want TENDER-2026-016 (15 seeded)", id)
	}
	if id, _ := a.nextID("job_positions", now.AddDate(1, 0, 0)); id != "JP-2027-001" {
		t.Errorf("next job id in a new year = %s, want JP-2027-001", id)
	}
}
