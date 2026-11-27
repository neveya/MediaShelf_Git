package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTermsConsentLifecycle(t *testing.T) {
	s := testServer(t)
	calls := 0
	decline := func(v, body string) (bool, error) {
		calls++
		if v != termsVersion || body != termsText {
			t.Fatal("wrong terms")
		}
		return false, nil
	}
	ok, e := s.ensureTerms(decline)
	if ok || e != nil || s.cfg.TermsConsent.Accepted {
		t.Fatal("decline accepted")
	}
	if _, e = os.Stat(s.configPath); !os.IsNotExist(e) {
		t.Fatal("decline saved")
	}
	accept := func(string, string) (bool, error) { calls++; return true, nil }
	ok, e = s.ensureTerms(accept)
	if !ok || e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(s.configPath)
	var cfg Config
	json.Unmarshal(b, &cfg)
	if cfg.TermsConsent.Version != termsVersion || cfg.TermsConsent.SHA256 != termsHash() || cfg.TermsConsent.AcceptedAt.IsZero() {
		t.Fatal("missing receipt")
	}
	s.cfg = cfg
	before := calls
	ok, e = s.ensureTerms(accept)
	if !ok || e != nil || calls != before {
		t.Fatal("repeated prompt")
	}
	s.cfg.TermsConsent.Version = "older"
	ok, e = s.ensureTerms(decline)
	if ok || e != nil || calls != before+1 {
		t.Fatal("old version accepted")
	}
	s.cfg.TermsConsent.Version = termsVersion
	s.cfg.TermsConsent.SHA256 = "changed"
	ok, _ = s.ensureTerms(decline)
	if ok {
		t.Fatal("hash mismatch accepted")
	}
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	old := s.cfg.TermsConsent
	ok, e = s.ensureTerms(accept)
	if ok || e == nil || s.cfg.TermsConsent != old {
		t.Fatal("save failure continued")
	}
	ok, e = s.ensureTerms(func(string, string) (bool, error) { return false, errors.New("prompt failed") })
	if ok || e == nil {
		t.Fatal("prompt failure continued")
	}
}
func TestLANOnlyAllRoutesAndSpoofing(t *testing.T) {
	s := testServer(t)
	s.cfg.LANOnly = true
	for _, addr := range []string{"127.0.0.1:1", "192.168.1.5:9000", "10.1.2.3:1", "172.16.2.1:5", "[::1]:1", "[fd12::1]:1"} {
		if !localPeer(addr) {
			t.Fatal("LAN rejected", addr)
		}
	}
	for _, addr := range []string{"8.8.8.8:1234", "100.64.0.2:1", "172.32.0.1:1", "[2001:4860::1]:1", "malformed", "169.254.1.2:1"} {
		if localPeer(addr) {
			t.Fatal("external accepted", addr)
		}
	}
	for _, path := range []string{"/", "/api/login", "/api/file", "/api/thumb", "/api/search", "/dav/"} {
		r := httptest.NewRequest("GET", "http://localhost:8787"+path, nil)
		r.RemoteAddr = "8.8.8.8:123"
		r.Header.Set("X-Forwarded-For", "192.168.1.1")
		w := httptest.NewRecorder()
		s.handler(false).ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://localhost:8787/", nil)
	r.RemoteAddr = "192.168.0.2:1"
	w := httptest.NewRecorder()
	s.handler(false).ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("LAN home")
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "True-Client-IP"} {
		r.Header.Set(name, "127.0.0.1")
		w = httptest.NewRecorder()
		s.handler(false).ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("proxy accepted", name)
		}
		r.Header.Del(name)
	}
	if w := request(s, true, "GET", "/api/network-policy", ""); w.Code != 200 {
		t.Fatal("admin locked out")
	}
}
func TestNetworkPolicySaveAndConnectionClose(t *testing.T) {
	s := testServer(t)
	c, peer := net.Pipe()
	defer c.Close()
	defer peer.Close()
	s.trackConnection(c, http.StateActive)
	if w := request(s, false, "POST", "/api/network-policy", `{"lanOnly":true}`); w.Code != 403 {
		t.Fatal("public policy change")
	}
	if w := request(s, true, "POST", "/api/network-policy", `{"lanOnly":true}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); err == nil {
		t.Fatal("stream remained open")
	}
	b, _ := os.ReadFile(s.configPath)
	var cfg Config
	json.Unmarshal(b, &cfg)
	if !cfg.LANOnly {
		t.Fatal("not persisted")
	}
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	if w := request(s, true, "POST", "/api/network-policy", `{"lanOnly":false}`); w.Code != 500 || !s.cfg.LANOnly {
		t.Fatal("no rollback")
	}
}
