package main

import (
	"net/http"
	"testing"
)

// getWithToken is like getJSON but sets the shared-secret header.
func getWithToken(t *testing.T, url, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Agent-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// /context returns cached consultant data and, with no session id, the list of
// live session ids: it must be behind the same token as /execute_tool.
func TestContextRequiresTokenWhenConfigured(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{SharedToken: "secret", MaxSessions: 10, MaxSessionResults: 5})

	if got := getWithToken(t, srv.URL+"/context", ""); got != http.StatusUnauthorized {
		t.Fatalf("/context without token: got %d, want 401", got)
	}
	if got := getWithToken(t, srv.URL+"/context?session_id=s1", "wrong"); got != http.StatusUnauthorized {
		t.Fatalf("/context with wrong token: got %d, want 401", got)
	}
	// Authorized but unknown session: 404, not 401 — and never auto-created.
	if got := getWithToken(t, srv.URL+"/context?session_id=s1", "secret"); got != http.StatusNotFound {
		t.Fatalf("/context with token, unknown session: got %d, want 404", got)
	}
}

func TestContextOpenWhenNoTokenConfigured(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{MaxSessions: 10, MaxSessionResults: 5})

	if got := getWithToken(t, srv.URL+"/context", ""); got != http.StatusOK {
		t.Fatalf("/context in tokenless dev mode: got %d, want 200", got)
	}
}
