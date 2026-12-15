package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestV1TokenScopesAreEnforcedForReadAndMutations(t *testing.T) {
	_, srv, client := testParityApp(t)
	v3LocalAuth(t, client, srv.URL)
	create := func(scopes []string) (string, int) {
		resp := doJSONReq(t, client, srv.URL, http.MethodPost, "/api/tokens", map[string]any{"name": "scope-test", "scopes": scopes})
		defer resp.Body.Close()
		var data struct{ Token string }
		_ = json.NewDecoder(resp.Body).Decode(&data)
		return data.Token, resp.StatusCode
	}
	invalid, status := create([]string{"superadmin"})
	if status != 400 || invalid != "" {
		t.Fatalf("unknown scope accepted: %d", status)
	}
	_, status = create([]string{"read", "read"})
	if status != 400 {
		t.Fatalf("duplicate scope accepted: %d", status)
	}
	readToken, status := create([]string{"read"})
	if status != 200 {
		t.Fatalf("read token creation: %d", status)
	}
	writeToken, status := create([]string{"write"})
	if status != 200 {
		t.Fatalf("write token creation: %d", status)
	}
	makeRequest := func(method, route, token string) int {
		req, err := http.NewRequest(method, srv.URL+route, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if got := makeRequest("GET", "/v1/agents", readToken); got != 200 {
		t.Fatalf("read scope cannot list: %d", got)
	}
	if got := makeRequest("GET", "/v1/groups", readToken); got != 200 {
		t.Fatalf("read scope cannot inspect groups: %d", got)
	}
	if got := makeRequest("GET", "/v1/groups", writeToken); got != 403 {
		t.Fatalf("write-only token read groups without scope: %d", got)
	}
	if got := makeRequest("POST", "/v1/memory", readToken); got != 403 {
		t.Fatalf("read token mutated: %d", got)
	}
	if got := makeRequest("POST", "/v1/teams/apply", readToken); got != 403 {
		t.Fatalf("read token applied team: %d", got)
	}
	if got := makeRequest("POST", "/v1/teams/apply", writeToken); got != 400 {
		t.Fatalf("write token did not reach team validation: %d", got)
	}
	if got := makeRequest("GET", "/v1/agents", writeToken); got != 403 {
		t.Fatalf("write token read without scope: %d", got)
	}
	if got := makeRequest("POST", "/v1/memory", writeToken); got != 400 {
		t.Fatalf("valid write did not reach validation: %d", got)
	}
}
