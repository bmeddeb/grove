package service

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/bmeddeb/grove/core/auth"
)

func (s *Service) verifiedIdentity(r *http.Request) (auth.Identity, error) {
	invalid := &Error{Code: "unauthenticated", Message: "a valid bearer token is required"}
	headers := r.Header.Values("Authorization")
	if s.Tokens == nil || len(headers) != 1 {
		return auth.Identity{}, invalid
	}
	parts := strings.Fields(headers[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return auth.Identity{}, invalid
	}
	identity, err := s.Tokens.VerifyIdentity(parts[1])
	if err != nil {
		return auth.Identity{}, invalid
	}
	active, err := s.Store.PrincipalActive(identity.Principal)
	if err != nil {
		return auth.Identity{}, wrap(err)
	}
	if !active {
		return auth.Identity{}, invalid
	}
	return identity, nil
}

// A configured token service disables the embedded, trusted-header identity path.
func (s *Service) principal(r *http.Request) string {
	if s.Tokens == nil {
		return r.Header.Get("X-Grove-Principal")
	}
	identity, err := s.verifiedIdentity(r)
	if err != nil || identity.AgentDocument != "" {
		return ""
	}
	kind, err := s.Store.PrincipalKind(identity.Principal)
	if err != nil || kind != "human" {
		return ""
	}
	return identity.Principal
}

func (s *Service) documentIdentity(r *http.Request, docID string) (auth.Identity, error) {
	if s.Tokens == nil && r.Header.Get("Authorization") == "" {
		return auth.Identity{Principal: s.principal(r)}, nil
	}
	identity, err := s.verifiedIdentity(r)
	if err != nil {
		return auth.Identity{}, err
	}
	if err := documentScope(identity, docID); err != nil {
		return auth.Identity{}, err
	}
	return identity, nil
}

func documentScope(identity auth.Identity, docID string) error {
	if identity.AgentDocument != "" && identity.AgentDocument != docID {
		return &Error{Code: "permission_denied", Message: "credential is scoped to another document"}
	}
	return nil
}

func (s *Service) exchangeHostToken(w http.ResponseWriter, r *http.Request) {
	if s.Tokens == nil || s.VerifyHostIdentity == nil {
		writeErr(w, &Error{Code: "unauthenticated", Message: "host identity verification is required"})
		return
	}
	var req struct {
		Assertion string `json:"assertion"`
	}
	if err := readJSONBody(w, r, &req, 32<<10); err != nil {
		writeErr(w, err)
		return
	}
	if req.Assertion == "" {
		writeErr(w, &Error{Code: "unauthenticated", Message: "a verified host assertion is required"})
		return
	}
	issuer, subject, err := s.VerifyHostIdentity(r.Context(), req.Assertion)
	if err != nil || issuer == "" || subject == "" {
		writeErr(w, &Error{Code: "unauthenticated", Message: "invalid host identity assertion"})
		return
	}
	adapter := &auth.Adapter{Store: s.Store, Tokens: s.Tokens}
	token, err := adapter.Exchange(issuer, subject)
	if err != nil {
		if errors.Is(err, auth.ErrUnknownIdentity) {
			writeErr(w, &Error{Code: "unknown_identity", Message: "no principal for the verified host identity"})
		} else {
			writeErr(w, wrap(err))
		}
		return
	}
	writeJSON(w, map[string]string{"token": token})
}

func readJSONBody(w http.ResponseWriter, r *http.Request, input any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(input)
	if err == nil {
		err = decoder.Decode(new(json.RawMessage))
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &Error{Code: "payload_too_large", Message: "request body exceeds the size limit"}
	}
	return &Error{Code: "invalid_command", Message: "bad request body"}
}
