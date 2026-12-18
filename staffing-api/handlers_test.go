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
	store, err := OpenStore(filepath.Join(t.TempDir(), "staffing.db"))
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

func TestListConsultantsFilters(t *testing.T) {
	srv, _ := newTestServer(t)

	_, _, all, _ := doJSON(t, "GET", srv.URL+"/api/consultants", nil, nil)
	total := len(items(t, all, "consultants"))
	if total == 0 {
		t.Fatal("seed produced no consultants")
	}

	// skills: every returned consultant holds (case-insensitively) the skill.
	status, _, body, _ := doJSON(t, "GET", srv.URL+"/api/consultants?skills=kubernetes", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	k8s := items(t, body, "consultants")
	if len(k8s) == 0 || len(k8s) >= total {
		t.Fatalf("skills filter returned %d of %d consultants", len(k8s), total)
	}
	for _, c := range k8s {
		if !consultantHasAnySkill(c, []string{"Kubernetes"}, "") {
			t.Errorf("%v has no Kubernetes skill", c["consultant_id"])
		}
	}
	if n, ok := body["total"].(float64); !ok || int(n) != len(k8s) {
		t.Errorf("total = %v, want %d", body["total"], len(k8s))
	}

	// available: true and false partition the full set.
	_, _, avail, _ := doJSON(t, "GET", srv.URL+"/api/consultants?available=true", nil, nil)
	_, _, busy, _ := doJSON(t, "GET", srv.URL+"/api/consultants?available=false", nil, nil)
	a, b := items(t, avail, "consultants"), items(t, busy, "consultants")
	if len(a)+len(b) != total || len(a) == 0 || len(b) == 0 {
		t.Fatalf("available split %d+%d != %d", len(a), len(b), total)
	}
	for _, c := range a {
		if !consultantAvailable(c) {
			t.Errorf("%v returned as available but is not", c["consultant_id"])
		}
	}

	// Combined filters narrow further.
	_, _, both, _ := doJSON(t, "GET", srv.URL+"/api/consultants?skills=Kubernetes&available=true", nil, nil)
	for _, c := range items(t, both, "consultants") {
		if !consultantAvailable(c) || !consultantHasAnySkill(c, []string{"Kubernetes"}, "") {
			t.Errorf("%v does not satisfy both filters", c["consultant_id"])
		}
	}
}

func TestListStaffingRequestsUrgency(t *testing.T) {
	srv, _ := newTestServer(t)
	_, _, all, _ := doJSON(t, "GET", srv.URL+"/api/staffing-requests", nil, nil)
	total := len(items(t, all, "staffing_requests"))

	_, _, body, _ := doJSON(t, "GET", srv.URL+"/api/staffing-requests?urgency=high", nil, nil)
	high := items(t, body, "staffing_requests")
	if len(high) == 0 || len(high) >= total {
		t.Fatalf("urgency filter returned %d of %d", len(high), total)
	}
	for _, sr := range high {
		if sr["urgency"] != "high" {
			t.Errorf("%v has urgency %v", sr["staffing_request_id"], sr["urgency"])
		}
	}
}

func TestGetByID(t *testing.T) {
	srv, _ := newTestServer(t)

	status, _, body, _ := doJSON(t, "GET", srv.URL+"/api/engagements/ENG-2026-001", nil, nil)
	if status != http.StatusOK || body["engagement_id"] != "ENG-2026-001" {
		t.Fatalf("GET engagement: %d %v", status, body)
	}
	status, _, body, _ = doJSON(t, "GET", srv.URL+"/api/staffing-requests/SR-2026-001", nil, nil)
	if status != http.StatusOK || body["staffing_request_id"] != "SR-2026-001" {
		t.Fatalf("GET staffing request: %d %v", status, body)
	}
	status, _, body, _ = doJSON(t, "GET", srv.URL+"/api/engagements/ENG-1999-999", nil, nil)
	if status != http.StatusNotFound || body["error"] == nil {
		t.Fatalf("unknown engagement: %d %v", status, body)
	}
}

// Seed proposals keep their own staffing request (they used to be all
// re-attached to the first one).
func TestSeedProposalsSpreadAcrossRequests(t *testing.T) {
	srv, _ := newTestServer(t)
	_, _, body, _ := doJSON(t, "GET", srv.URL+"/api/staffing-requests/SR-2026-002/proposals", nil, nil)
	proposals := items(t, body, "proposals")
	if len(proposals) == 0 {
		t.Fatal("SR-2026-002 has no seeded proposals")
	}
	for _, p := range proposals {
		if p["staffing_request_id"] != "SR-2026-002" {
			t.Errorf("proposal %v belongs to %v", p["proposal_id"], p["staffing_request_id"])
		}
	}
}

func TestCreateEngagementIdempotencyReplay(t *testing.T) {
	srv, store := newTestServer(t)
	before, _ := store.count("engagements")

	payload := map[string]interface{}{
		"engagement_name": "Public Sector Cloud Migration",
		"priority":        "high",
		"required_skills": []string{"Azure", "Terraform"},
	}
	hdr := map[string]string{"Idempotency-Key": "key-A"}

	s1, h1, b1, raw1 := doJSON(t, "POST", srv.URL+"/api/engagements", payload, hdr)
	if s1 != http.StatusCreated {
		t.Fatalf("first POST: %d %s", s1, raw1)
	}
	wantID := fmt.Sprintf("ENG-%d-", time.Now().Year())
	id1, _ := b1["engagement_id"].(string)
	if !strings.HasPrefix(id1, wantID) {
		t.Errorf("new engagement id %q does not have the ENG-YYYY-NNN shape", id1)
	}
	if h1.Get("Idempotent-Replayed") != "" {
		t.Error("first request must not be marked as replayed")
	}
	if sc, ok := b1["staffing_coverage"].(map[string]interface{}); !ok || sc["covered"] != false {
		t.Errorf("new engagement should start uncovered, got %v", b1["staffing_coverage"])
	}

	// Same key: identical status and body, no second write.
	s2, h2, _, raw2 := doJSON(t, "POST", srv.URL+"/api/engagements", payload, hdr)
	if s2 != s1 || raw2 != raw1 {
		t.Fatalf("replay differs: %d %s vs %d %s", s2, raw2, s1, raw1)
	}
	if h2.Get("Idempotent-Replayed") != "true" {
		t.Error("replayed response should carry Idempotent-Replayed: true")
	}
	if n, _ := store.count("engagements"); n != before+1 {
		t.Fatalf("engagements count %d after replay, want %d", n, before+1)
	}

	// Different key: a second record with a new id.
	s3, _, b3, raw3 := doJSON(t, "POST", srv.URL+"/api/engagements", payload, map[string]string{"Idempotency-Key": "key-B"})
	if s3 != http.StatusCreated {
		t.Fatalf("second key POST: %d %s", s3, raw3)
	}
	if b3["engagement_id"] == id1 {
		t.Fatalf("different key reused id %v", id1)
	}
	if n, _ := store.count("engagements"); n != before+2 {
		t.Fatalf("engagements count %d, want %d", n, before+2)
	}

	// No key at all: behaves as a plain create.
	if s, _, _, raw := doJSON(t, "POST", srv.URL+"/api/engagements", payload, nil); s != http.StatusCreated {
		t.Fatalf("POST without key: %d %s", s, raw)
	}
	if n, _ := store.count("engagements"); n != before+3 {
		t.Fatalf("engagements count %d, want %d", n, before+3)
	}
}

func TestIdempotencyOnPut(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Idempotency-Key": "put-1"}
	url := srv.URL + "/api/consultants/CON-10001/availability"

	s1, _, _, raw1 := doJSON(t, "PUT", url, map[string]interface{}{"available": false, "current_engagement": "P1"}, hdr)
	if s1 != http.StatusOK {
		t.Fatalf("PUT: %d %s", s1, raw1)
	}
	// Same key with a different body is NOT applied: the first response replays.
	s2, _, _, raw2 := doJSON(t, "PUT", url, map[string]interface{}{"available": true, "current_engagement": "P2"}, hdr)
	if s2 != s1 || raw2 != raw1 {
		t.Fatalf("replay differs: %s vs %s", raw2, raw1)
	}
	_, _, c, _ := doJSON(t, "GET", srv.URL+"/api/consultants/CON-10001", nil, nil)
	avail, _ := c["availability"].(map[string]interface{})
	if avail["current_engagement"] != "P1" {
		t.Fatalf("second PUT was applied: %v", avail)
	}
}

func TestCreateRejectsExistingID(t *testing.T) {
	srv, _ := newTestServer(t)
	s, _, body, _ := doJSON(t, "POST", srv.URL+"/api/engagements",
		map[string]interface{}{"engagement_id": "ENG-2026-001", "engagement_name": "overwrite attempt"}, nil)
	if s != http.StatusConflict {
		t.Fatalf("POST with an existing id: %d %v", s, body)
	}
	_, _, e1, _ := doJSON(t, "GET", srv.URL+"/api/engagements/ENG-2026-001", nil, nil)
	if e1["engagement_name"] == "overwrite attempt" {
		t.Fatal("existing engagement was overwritten")
	}
}

func TestCreateProposal(t *testing.T) {
	srv, _ := newTestServer(t)
	_, _, request, _ := doJSON(t, "GET", srv.URL+"/api/staffing-requests/SR-2026-003", nil, nil)
	before, _ := request["proposals_received"].(float64)

	s, _, body, raw := doJSON(t, "POST", srv.URL+"/api/staffing-requests/SR-2026-003/proposals",
		map[string]interface{}{"full_name": "Test Contractor", "match_score": 80}, map[string]string{"Idempotency-Key": "prop-1"})
	if s != http.StatusCreated {
		t.Fatalf("POST proposal: %d %s", s, raw)
	}
	if body["status"] != "submitted" || body["staffing_request_id"] != "SR-2026-003" {
		t.Errorf("unexpected proposal %v", body)
	}
	if id, _ := body["proposal_id"].(string); !strings.HasPrefix(id, fmt.Sprintf("PROP-%d-", time.Now().Year())) {
		t.Errorf("proposal_id %q has the wrong shape", id)
	}
	// Replay does not bump the counter a second time.
	doJSON(t, "POST", srv.URL+"/api/staffing-requests/SR-2026-003/proposals",
		map[string]interface{}{"full_name": "Test Contractor", "match_score": 80}, map[string]string{"Idempotency-Key": "prop-1"})
	_, _, request, _ = doJSON(t, "GET", srv.URL+"/api/staffing-requests/SR-2026-003", nil, nil)
	if after, _ := request["proposals_received"].(float64); after != before+1 {
		t.Errorf("proposals_received %v, want %v", after, before+1)
	}

	s, _, _, _ = doJSON(t, "POST", srv.URL+"/api/staffing-requests/SR-1999-999/proposals",
		map[string]interface{}{"full_name": "X"}, nil)
	if s != http.StatusNotFound {
		t.Errorf("proposal on unknown staffing request: %d, want 404", s)
	}
}

func TestNextIDSequence(t *testing.T) {
	_, store := newTestServer(t)
	a := NewAPI(store)
	now := time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC)
	id, err := a.nextID("engagements", now)
	if err != nil {
		t.Fatal(err)
	}
	if id != "ENG-2026-016" {
		t.Errorf("next engagement id = %s, want ENG-2026-016 (15 seeded)", id)
	}
	if id, _ := a.nextID("staffing_requests", now.AddDate(1, 0, 0)); id != "SR-2027-001" {
		t.Errorf("next staffing request id in a new year = %s, want SR-2027-001", id)
	}
}
