package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
)

type consoleSessionIdentity struct {
	DisplayName    string   `json:"display_name"`
	Subject        string   `json:"subject,omitempty"`
	OrganizationID string   `json:"organization_id,omitempty"`
	ApplicationID  string   `json:"application_id,omitempty"`
	ClientID       string   `json:"client_id,omitempty"`
	Scopes         []string `json:"scopes,omitempty"`
}

type consoleSessionPayload struct {
	OK          bool                   `json:"ok"`
	Environment string                 `json:"environment"`
	Identity    consoleSessionIdentity `json:"identity"`
}

func consoleSessionContextHandler(cfg config, store sessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Browser-session liveness is owned by the Go BFF/Redis session, not by
		// Gateway readiness. The access token was validated when the session was
		// established and managed sessions refresh/revalidate it before expiry.
		// Revalidating through /v1/models here made a transient Gateway/JWKS error
		// destructive: the cookie was deleted and every parallel dashboard fetch
		// immediately cascaded into 401 responses.
		token := presentedToken(r.Context(), r, store)
		if token == "" {
			w.Header().Set("X-Ciatto-Auth-Layer", "session")
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Sessão não encontrada ou expirada.")
			return
		}

		// Claims are display metadata only. Authorization remains exclusively in
		// the Gateway, which validates the server-side bearer on every protected
		// resource request.
		identity := displayIdentityFromValidatedToken(token)
		writeJSON(w, http.StatusOK, consoleSessionPayload{
			OK:          true,
			Environment: strings.ToLower(strings.TrimSpace(cfg.environment)),
			Identity:    identity,
		})
	}
}

func displayIdentityFromValidatedToken(token string) consoleSessionIdentity {
	identity := consoleSessionIdentity{DisplayName: "Ciatto Account"}
	claims := tokenMetadata(token)

	identity.Subject = claimString(claims, "sub")
	identity.OrganizationID = firstClaimString(claims, "org_id", "organization_id")
	identity.ApplicationID = firstClaimString(claims, "app_id", "application_id")
	identity.ClientID = claimString(claims, "client_id")
	identity.Scopes = claimScopes(claims)
	identity.DisplayName = firstClaimString(claims, "name", "preferred_username", "email", "sub")
	if identity.DisplayName == "" {
		identity.DisplayName = "Ciatto Account"
	}
	return identity
}

func firstClaimString(claims map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := claimString(claims, key); value != "" {
			return value
		}
	}
	return ""
}

func claimString(claims map[string]any, key string) string {
	value, _ := claims[key].(string)
	return strings.TrimSpace(value)
}

func claimScopes(claims map[string]any) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0)
	appendScope := func(value string) {
		for _, scope := range strings.Fields(value) {
			if _, exists := seen[scope]; exists {
				continue
			}
			seen[scope] = struct{}{}
			out = append(out, scope)
		}
	}
	appendScope(claimString(claims, "scope"))
	switch value := claims["scp"].(type) {
	case string:
		appendScope(value)
	case []any:
		for _, item := range value {
			if scope, ok := item.(string); ok {
				appendScope(scope)
			}
		}
	}
	return out
}

// Decoding alone never authenticates a token; callers must validate it first.
func tokenMetadata(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	return claims
}
