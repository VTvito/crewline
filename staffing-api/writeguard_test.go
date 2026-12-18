package main

import (
	"net/http"
	"strings"
	"testing"
)

// The write guard is what stops a client from mutating staffing data by calling
// this service directly, which would skip the tool server and therefore the
// human-in-the-loop confirmation gate. staffingAPIToken is a package-level var
// read from the environment at startup, so the tests set it directly.
func withToken(t *testing.T, token string) {
	t.Helper()
	old := staffingAPIToken
	staffingAPIToken = token
	t.Cleanup(func() { staffingAPIToken = old })
}

func TestWriteGuardRejectsMissingToken(t *testing.T) {
	withToken(t, "secret")
	srv, _ := newTestServer(t)

	status, _, body, _ := doJSON(t, http.MethodPost, srv.URL+"/api/engagements",
		map[string]interface{}{"engagement_name": "Intruder", "expected_start": "2027-01-01"}, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("POST without token: got %d, want 401 (body %v)", status, body)
	}

	status, _, _, _ = doJSON(t, http.MethodPost, srv.URL+"/api/engagements",
		map[string]interface{}{"engagement_name": "Intruder"}, map[string]string{"X-Agent-Token": "wrong"})
	if status != http.StatusUnauthorized {
		t.Fatalf("POST with wrong token: got %d, want 401", status)
	}
}

func TestWriteGuardAcceptsValidToken(t *testing.T) {
	withToken(t, "secret")
	srv, _ := newTestServer(t)

	status, _, body, raw := doJSON(t, http.MethodPost, srv.URL+"/api/engagements",
		map[string]interface{}{"engagement_name": "Authorized", "expected_start": "2027-01-01"},
		map[string]string{"X-Agent-Token": "secret"})
	if status != http.StatusCreated {
		t.Fatalf("POST with token: got %d, want 201 (%s)", status, raw)
	}
	if body["engagement_id"] == nil {
		t.Fatalf("created engagement has no id: %s", raw)
	}
}

func TestWriteGuardLeavesReadsOpen(t *testing.T) {
	withToken(t, "secret")
	srv, _ := newTestServer(t)

	status, _, body, _ := doJSON(t, http.MethodGet, srv.URL+"/api/engagements", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET without token: got %d, want 200", status)
	}
	if body["engagements"] == nil {
		t.Fatalf("GET returned no engagements: %v", body)
	}
}

// A cross-site form can only send text/plain, multipart or urlencoded bodies and
// is not preflighted, so requiring a JSON content type blocks browser CSRF even
// when no token is configured.
func TestWriteGuardRejectsNonJSONContentType(t *testing.T) {
	withToken(t, "")
	srv, _ := newTestServer(t)

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/engagements",
		strings.NewReader(`{"engagement_name":"CSRF","expected_start":"2027-01-01"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain POST: got %d, want 415", resp.StatusCode)
	}
}

func TestWriteGuardAllowsJSONWithCharset(t *testing.T) {
	withToken(t, "")
	srv, _ := newTestServer(t)

	status, _, _, raw := doJSON(t, http.MethodPost, srv.URL+"/api/engagements",
		map[string]interface{}{"engagement_name": "With charset", "expected_start": "2027-01-01"},
		map[string]string{"Content-Type": "application/json; charset=utf-8"})
	if status != http.StatusCreated {
		t.Fatalf("application/json; charset=utf-8: got %d, want 201 (%s)", status, raw)
	}
}
