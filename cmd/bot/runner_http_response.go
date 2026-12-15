package main

import (
	"encoding/json"
	"net/http"
)

// Runner responses may contain screenshots, session state or user data.
// Preserve valid JSON bytes without re-encoding, but never cache them or
// report a malformed upstream response as a successful operation.
func writeRunnerJSON(w http.ResponseWriter, data json.RawMessage) {
	if !json.Valid(data) {
		writeError(w, http.StatusBadGateway, "RUNNER_INVALID_RESPONSE", "O executor retornou uma resposta inválida.")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
