package plugavel

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"time"
)

const coreIssuer = "https://id.ciatto.app"
const coreJWKS = coreIssuer + "/.well-known/jwks.json"

var ErrInvalidConsent = errors.New("Plugavel consent identity not verified")

type signingKey struct {
	ID string `json:"kid"`
	Algorithm string `json:"alg"`
	Type string `json:"kty"`
	Use string `json:"use"`
	Modulus string `json:"n"`
	Exponent string `json:"e"`
}

// VerifyConsentIdentity checks the dedicated Core ID token returned when
// redeeming the state-bound authorization code. clientID and nonce must come
// from the pending connection, and owner must be freshly authenticated against
// the AgentBot workspace. An ID token does not verify the Plugável organization
// or authorize Router access. Both must be confirmed separately.
func (c *Client) VerifyConsentIdentity(ctx context.Context, idToken, clientID, nonce, owner string) error {
	if len(idToken) > 16<<10 || clientID == "" || len(nonce) < 24 || owner == "" {
		return ErrInvalidConsent
	}
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return ErrInvalidConsent
	}
	var header struct {
		Algorithm string `json:"alg"`
		ID string `json:"kid"`
		Critical []string `json:"crit"`
	}
	if !decodeJWTPart(parts[0], &header) || header.Algorithm != "RS256" || header.ID == "" || len(header.ID) > 128 || len(header.Critical) != 0 {
		return ErrInvalidConsent
	}
	var jwks struct { Keys []signingKey `json:"keys"` }
	if err := c.request(ctx, "", "GET", coreJWKS, nil, &jwks); err != nil {
		return ErrInvalidConsent
	}
	return verifyConsentClaims(parts, header.ID, jwks.Keys, clientID, nonce, owner, time.Now().UTC())
}

func decodeJWTPart(value string, into any) bool {
	b, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && json.Unmarshal(b, into) == nil
}

func verifyConsentClaims(parts []string, kid string, keys []signingKey, clientID, nonce, owner string, now time.Time) error {
	var key *rsa.PublicKey
	for _, entry := range keys {
		if entry.ID != kid {
			continue
		}
		if key != nil || entry.Type != "RSA" || entry.Algorithm != "RS256" || entry.Use != "sig" {
			return ErrInvalidConsent
		}
		n, nErr := base64.RawURLEncoding.DecodeString(entry.Modulus)
		e, eErr := base64.RawURLEncoding.DecodeString(entry.Exponent)
		if nErr != nil || eErr != nil || len(n) < 256 || len(n) > 512 || len(e) != 3 || e[0] != 1 || e[1] != 0 || e[2] != 1 {
			return ErrInvalidConsent
		}
		key = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: 65537}
		if key.N.BitLen() < 2048 {
			return ErrInvalidConsent
		}
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err != nil || key == nil || rsa.VerifyPKCS1v15(key, crypto.SHA256, hash[:], sig) != nil {
		return ErrInvalidConsent
	}
	var claims struct {
		Issuer string `json:"iss"`
		Subject string `json:"sub"`
		Audience json.RawMessage `json:"aud"`
		AuthorizedParty string `json:"azp"`
		Nonce string `json:"nonce"`
		Expires int64 `json:"exp"`
		Issued int64 `json:"iat"`
	}
	if !decodeJWTPart(parts[1], &claims) {
		return ErrInvalidConsent
	}
	var aud string
	if json.Unmarshal(claims.Audience, &aud) != nil {
		var list []string
		if json.Unmarshal(claims.Audience, &list) != nil || len(list) != 1 {
			return ErrInvalidConsent
		}
		aud = list[0]
	}
	if claims.Issuer != coreIssuer || claims.Subject != owner || aud != clientID ||
		claims.AuthorizedParty != clientID ||
		subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 ||
		claims.Issued < now.Add(-12*time.Minute).Unix() || claims.Issued > now.Add(time.Minute).Unix() ||
		claims.Expires <= now.Unix() || claims.Expires <= claims.Issued || claims.Expires - claims.Issued > 900 {
		return ErrInvalidConsent
	}
	return nil
}
