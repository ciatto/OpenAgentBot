package main

import (
	"context"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/aitoken"
)

var errAICredentialsUnavailable = aitoken.ErrUnavailable

type aiTokenSource interface {
	Token(context.Context) (string, error)
}

type clientCredentialsAIToken struct {
	inference  *aitoken.Source
	catalog    *aitoken.Source
	embeddings *aitoken.Source
}

func newClientCredentialsAIToken(cfg config) aiTokenSource {
	if !aitoken.ValidEndpoint(cfg.gatewayURL) {
		return nil
	}
	base := aitoken.Config{Issuer: cfg.serviceIssuer(), ClientID: cfg.aiClientID, ClientSecret: cfg.aiClientSecret, Audience: cfg.aiAudience, Scopes: []string{"ai:generate"}}
	inference, err := aitoken.New(base)
	if err != nil {
		return nil
	}
	source := &clientCredentialsAIToken{inference: inference}
	base.Scopes = []string{"ai:models:read"}
	source.catalog, _ = aitoken.New(base)
	// Embeddings remain independently authorized and never fall back to inference.
	if cfg.knowledgeEmbeddingModel != "" && cfg.knowledgeEmbeddingRevision != "" {
		base.Scopes = []string{"ai:embeddings"}
		source.embeddings, _ = aitoken.New(base)
	}
	return source
}

func (s *clientCredentialsAIToken) Token(ctx context.Context) (string, error) {
	if s == nil || s.inference == nil {
		return "", errAICredentialsUnavailable
	}
	return s.inference.Token(ctx)
}

func (a *application) aiBearer(ctx context.Context) (string, error) {
	if a == nil || a.ai == nil {
		return "", errAICredentialsUnavailable
	}
	value, err := a.ai.Token(ctx)
	if err != nil {
		return "", err
	}
	if value == "" || strings.ContainsAny(value, " \t\r\n\x00") {
		return "", errAICredentialsUnavailable
	}
	return value, nil
}

type aiCatalogTokenSource interface {
	CatalogToken(context.Context) (string, error)
}

func (s *clientCredentialsAIToken) CatalogToken(ctx context.Context) (string, error) {
	if s == nil || s.catalog == nil {
		return "", errAICredentialsUnavailable
	}
	return s.catalog.Token(ctx)
}

func (a *application) aiModelCatalogBearer(ctx context.Context) (string, error) {
	if a == nil || a.ai == nil {
		return "", errAICredentialsUnavailable
	}
	source, ok := a.ai.(aiCatalogTokenSource)
	if !ok {
		return "", errAICredentialsUnavailable
	}
	value, err := source.CatalogToken(ctx)
	if err != nil {
		return "", err
	}
	if value == "" || strings.ContainsAny(value, " \t\r\n\x00") {
		return "", errAICredentialsUnavailable
	}
	return value, nil
}

// The optional service issuer is independent of human OIDC. The legacy
// explicitly configured issuer remains supported; no hosted default exists.
func (c config) serviceIssuer() string {
	if strings.TrimSpace(c.aiIssuer) != "" {
		return strings.TrimSpace(c.aiIssuer)
	}
	return strings.TrimSpace(c.coreIssuer)
}
