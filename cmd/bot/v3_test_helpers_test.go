package main

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func v3LocalAuth(t *testing.T, client *http.Client, baseURL string) {
	t.Helper()
	resp := doJSONReq(t, client, baseURL, http.MethodPost, "/api/auth/local", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("local auth failed (%d): %s", resp.StatusCode, b)
	}
}

func v3DecodeJSON(t *testing.T, resp *http.Response, target any) {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode json failed (%v): %s", err, string(raw))
	}
}
