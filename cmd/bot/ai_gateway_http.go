package main

import (
	"net/http"
	"time"
)

// A gateway call carries private prompts, service credentials, or workspace
// assets. A redirect is an upstream error, not consent to change destinations.
func newAIGatewayClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
