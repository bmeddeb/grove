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
	ErrInvalidToken    = errors.New("invalid_token")
	ErrExpiredToken    = errors.New("expired_token")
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
	Principal     string `json:"principal"`
	Exp           int64  `json:"exp"`
	AgentDocument string `json:"agentDocument,omitempty"`
}

// Identity contains the verified actor and its optional agent document scope.
type Identity struct {
	Principal     string
	AgentDocument string
}

func (t *TokenService) sign(payload string) string {
	mac := hmac.New(sha256.New, t.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (t *TokenService) Issue(principal string) (string, error) {
	return t.issue(principal, "")
}

// IssueAgent is for trusted hosts provisioning an agent for one document.
func (t *TokenService) IssueAgent(principal, documentID string) (string, error) {
	if documentID == "" {
		return "", ErrInvalidToken
	}
	return t.issue(principal, documentID)
}

func (t *TokenService) issue(principal, documentID string) (string, error) {
	if principal == "" {
		return "", ErrInvalidToken
	}
	c := claims{Principal: principal, Exp: time.Now().Add(t.ttl).Unix(), AgentDocument: documentID}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(raw)
	return p + "." + t.sign(p), nil
}

func (t *TokenService) Verify(token string) (string, error) {
	identity, err := t.VerifyIdentity(token)
	if err != nil {
		return "", err
	}
	if identity.AgentDocument != "" {
		return "", ErrInvalidToken
	}
	return identity.Principal, nil
}

// VerifyIdentity verifies signatures and returns the bound scope. A caller
// admitting scoped credentials must check the scope against its target.
func (t *TokenService) VerifyIdentity(token string) (Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return Identity{}, ErrInvalidToken
	}
	if !hmac.Equal([]byte(t.sign(parts[0])), []byte(parts[1])) {
		return Identity{}, ErrInvalidToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Identity{}, ErrInvalidToken
	}
	var c claims
	if err := json.Unmarshal(raw, &c); err != nil || c.Principal == "" {
		return Identity{}, ErrInvalidToken
	}
	if time.Now().Unix() >= c.Exp {
		return Identity{}, ErrExpiredToken
	}
	return Identity{Principal: c.Principal, AgentDocument: c.AgentDocument}, nil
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
