package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Human identity is established exclusively by Ciatto Account (Core). Since
// INC-CIATTO-AI-2026-10-26 the AI Gateway rejects human bearers, so it can no
// longer serve as the login oracle; Core's revocation-aware /oauth/userinfo is
// the authority, and the Bot's own membership tables decide workspace access.
var (
	errHumanRejected    = errors.New("Ciatto Account rejected the human session")
	errCoreUnavailable  = errors.New("Ciatto Account is temporarily unavailable")
	errWorkspaceAccess  = errors.New("Ciatto Account has no Bot workspace access")
	errWorkspaceOwnerOp = errors.New("workspace owner permission required")
)

type humanIdentity struct {
	Issuer        string
	Subject       string
	ClientID      string
	Email         string
	EmailVerified bool
	DisplayName   string
}

// verifyHumanClaims checks the shape of a Core-issued human access token for
// this Bot's own login client. Decoding alone never authenticates; callers must
// also complete verifyHumanToken's server-side Core check.
func verifyHumanClaims(cfg config, token string) (humanIdentity, error) {
	claims := tokenMetadata(token)
	id := humanIdentity{
		Issuer:   strings.TrimRight(claimString(claims, "iss"), "/"),
		Subject:  claimString(claims, "sub"),
		ClientID: claimString(claims, "client_id"),
	}
	principal := claimString(claims, "principal_type")
	if claims == nil || id.Subject == "" || len(id.Subject) > 512 || cfg.coreClientID == "" ||
		id.Issuer == "" || id.Issuer != strings.TrimRight(cfg.coreIssuer, "/") ||
		id.ClientID != cfg.coreClientID || claimString(claims, "typ") != "access" ||
		(principal != "" && principal != "user") || !tokenAudienceContains(claims, cfg.coreClientID) {
		return humanIdentity{}, errHumanRejected
	}
	id.DisplayName = firstClaimString(claims, "name", "preferred_username", "email")
	return id, nil
}

func tokenAudienceContains(claims map[string]any, want string) bool {
	switch aud := claims["aud"].(type) {
	case string:
		return aud == want
	case []any:
		for _, v := range aud {
			if s, ok := v.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

// verifyHumanToken validates the bearer against Core on every call so that
// revoked sessions, disabled users and rotated clients fail closed.
func verifyHumanToken(ctx context.Context, cfg config, token string) (humanIdentity, error) {
	token = strings.TrimSpace(token)
	id, err := verifyHumanClaims(cfg, token)
	if err != nil {
		return humanIdentity{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cfg.coreIssuer, "/")+"/oauth/userinfo", nil)
	if err != nil {
		return humanIdentity{}, errCoreUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return humanIdentity{}, errCoreUnavailable
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return humanIdentity{}, errHumanRejected
	default:
		return humanIdentity{}, errCoreUnavailable
	}
	var info struct {
		Subject       string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&info); err != nil {
		return humanIdentity{}, errCoreUnavailable
	}
	// The token's subject must be exactly the subject Core resolves for it.
	if info.Subject == "" || info.Subject != id.Subject {
		return humanIdentity{}, errHumanRejected
	}
	id.Email = normalizeEmail(info.Email)
	id.EmailVerified = info.EmailVerified && id.Email != ""
	if name := strings.TrimSpace(info.Name); name != "" {
		id.DisplayName = name
	}
	if id.DisplayName == "" {
		id.DisplayName = id.Email
	}
	return id, nil
}

func normalizeEmail(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) > 254 || strings.Count(value, "@") != 1 || strings.HasPrefix(value, "@") || strings.HasSuffix(value, "@") || strings.ContainsAny(value, " \t\r\n\x00<>\"'") {
		return ""
	}
	return value
}
