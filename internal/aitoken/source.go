// Package aitoken implements an operator-configured OAuth service token source.
package aitoken

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrUnavailable = errors.New("AI service credential unavailable")

const maxResponse = 64 << 10

type Config struct {
	Issuer, ClientID, ClientSecret, Audience string
	Scopes                                   []string
}

type Source struct {
	cfg        Config
	issuer     *url.URL
	client     *http.Client
	gate       chan struct{}
	token      string
	validUntil time.Time
}

func safeURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return nil, ErrUnavailable
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || ip == nil || !ip.IsLoopback() {
			return nil, ErrUnavailable
		}
	}
	return u, nil
}

// ValidEndpoint accepts HTTPS or an explicit loopback HTTP endpoint.
func ValidEndpoint(raw string) bool {
	_, err := safeURL(strings.TrimSpace(raw))
	return err == nil
}

func New(cfg Config) (*Source, error) {
	cfg.Issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.Audience = strings.TrimSpace(cfg.Audience)
	if cfg.ClientID == "" || strings.TrimSpace(cfg.ClientSecret) == "" || cfg.Audience == "" || len(cfg.Scopes) == 0 {
		return nil, ErrUnavailable
	}
	if strings.ContainsAny(cfg.ClientID+cfg.ClientSecret+cfg.Audience, "\x00\r\n") {
		return nil, ErrUnavailable
	}
	issuer, err := safeURL(cfg.Issuer)
	if err != nil {
		return nil, ErrUnavailable
	}
	seen := map[string]bool{}
	for _, scope := range cfg.Scopes {
		if scope == "" || strings.ContainsAny(scope, " \t\r\n\x00") || seen[scope] {
			return nil, ErrUnavailable
		}
		seen[scope] = true
	}
	cfg.Scopes = append([]string(nil), cfg.Scopes...)
	return &Source{cfg: cfg, issuer: issuer, gate: make(chan struct{}, 1), client: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (s *Source) Token(ctx context.Context) (string, error) {
	if s == nil || s.gate == nil {
		return "", ErrUnavailable
	}
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.token != "" && time.Now().Before(s.validUntil) {
		return s.token, nil
	}
	s.token = ""
	s.validUntil = time.Time{}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var discovery struct {
		Issuer        string `json:"issuer"`
		TokenEndpoint string `json:"token_endpoint"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.Issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return "", ErrUnavailable
	}
	if err = s.read(req, &discovery); err != nil {
		return "", err
	}
	if strings.TrimRight(discovery.Issuer, "/") != s.cfg.Issuer {
		return "", ErrUnavailable
	}
	endpoint, err := safeURL(discovery.TokenEndpoint)
	if err != nil || endpoint.Scheme != s.issuer.Scheme || !strings.EqualFold(endpoint.Host, s.issuer.Host) {
		return "", ErrUnavailable
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {s.cfg.ClientID}, "client_secret": {s.cfg.ClientSecret}, "audience": {s.cfg.Audience}, "scope": {strings.Join(s.cfg.Scopes, " ")}}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var response struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Scope       string `json:"scope"`
	}
	if err = s.read(req, &response); err != nil {
		return "", err
	}
	if response.AccessToken == "" || strings.ContainsAny(response.AccessToken, " \t\r\n\x00") || !strings.EqualFold(response.TokenType, "Bearer") || response.ExpiresIn <= 0 || response.ExpiresIn > 86400 {
		return "", ErrUnavailable
	}
	if response.Scope != "" {
		requested := map[string]bool{}
		for _, v := range s.cfg.Scopes {
			requested[v] = true
		}
		for _, v := range strings.Fields(response.Scope) {
			if !requested[v] {
				return "", ErrUnavailable
			}
			delete(requested, v)
		}
		if len(requested) != 0 {
			return "", ErrUnavailable
		}
	}
	ttl := time.Duration(response.ExpiresIn) * time.Second
	if ttl > 30*time.Second {
		s.token = response.AccessToken
		s.validUntil = time.Now().Add(min(ttl-30*time.Second, 5*time.Minute))
	}
	return response.AccessToken, nil
}

func (s *Source) read(req *http.Request, out any) error {
	resp, err := s.client.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return req.Context().Err()
		}
		return ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrUnavailable
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(b) > maxResponse || json.Unmarshal(b, out) != nil {
		return ErrUnavailable
	}
	return nil
}
