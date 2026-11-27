package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"
	"time"
)

const termsVersion = "1.0"

//go:embed LICENSE.txt
var termsText string

type TermsConsent struct {
	Accepted   bool      `json:"accepted"`
	Version    string    `json:"version"`
	SHA256     string    `json:"sha256"`
	AcceptedAt time.Time `json:"acceptedAt"`
}

func termsHash() string { sum := sha256.Sum256([]byte(termsText)); return hex.EncodeToString(sum[:]) }
func (s *Server) ensureTerms(prompt func(string, string) (bool, error)) (bool, error) {
	c := s.cfg.TermsConsent
	if c.Accepted && c.Version == termsVersion && c.SHA256 == termsHash() && !c.AcceptedAt.IsZero() {
		return true, nil
	}
	yes, err := prompt(termsVersion, termsText)
	if err != nil || !yes {
		return false, err
	}
	s.cfg.TermsConsent = TermsConsent{true, termsVersion, termsHash(), time.Now().UTC()}
	if err = s.save(); err != nil {
		s.cfg.TermsConsent = c
		return false, err
	}
	return true, nil
}
func (s *Server) termsInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		fail(w, 405, "GET required")
		return
	}
	s.mu.Lock()
	consent := s.cfg.TermsConsent
	s.mu.Unlock()
	jsonOut(w, map[string]any{"version": termsVersion, "text": termsText, "consent": consent})
}
