// Package auth issues and verifies short-lived Grove tokens (HMAC-SHA256) and
// exchanges host identity assertions (issuer/subject) for Grove tokens. Raw host
// provider tokens are never stored.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/bmeddeb/grove/core/store"
)

var (
	ErrInvalidToken   = errors.New("invalid_token")
	ErrExpiredToken   = errors.New("expired_token")
	ErrUnknownIdentity = errors.New("unknown_identity")
)

type TokenService struct {
	secret []byte
	ttl    time.Duration
}

func NewTokenService(secret string, ttl time.Duration) *TokenService {
	return &TokenService{secret: []byte(secret), ttl: ttl}
}

type claims struct {
	Principal string `json:"principal"`
	Exp       int64  `json:"exp"`
}

func (t *TokenService) sign(payload string) string {
	mac := hmac.New(sha256.New, t.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (t *TokenService) Issue(principal string) (string, error) {
	c := claims{Principal: principal, Exp: time.Now().Add(t.ttl).Unix()}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(raw)
	return p + "." + t.sign(p), nil
}

func (t *TokenService) Verify(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", ErrInvalidToken
	}
	if !hmac.Equal([]byte(t.sign(parts[0])), []byte(parts[1])) {
		return "", ErrInvalidToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", ErrInvalidToken
	}
	var c claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return "", ErrInvalidToken
	}
	if time.Now().Unix() > c.Exp {
		return "", ErrExpiredToken
	}
	return c.Principal, nil
}

// Adapter exchanges a host IdP assertion for a short-lived Grove token.
type Adapter struct {
	Store  *store.Store
	Tokens *TokenService
}

func (a *Adapter) Exchange(issuer, subject string) (string, error) {
	pid, err := a.Store.ResolvePrincipal(issuer, subject)
	if err != nil {
		return "", err
	}
	if pid == "" {
		return "", ErrUnknownIdentity
	}
	return a.Tokens.Issue(pid)
}