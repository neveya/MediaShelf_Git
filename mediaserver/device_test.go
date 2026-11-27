package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type browserFixture struct{ cookies map[string]*http.Cookie }

func (b *browserFixture) call(s *Server, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:8787"+path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:1234"
	r.Header.Set("User-Agent", "Identical browser")
	r.Header.Set("X-Media-Request", "1")
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.handler(false).ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		b.cookies[c.Name] = c
	}
	return w
}
func loginBrowser(t *testing.T, s *Server) *browserFixture {
	t.Helper()
	b := &browserFixture{map[string]*http.Cookie{}}
	w := b.call(s, "POST", "/api/login", `{"password":"test-password"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = b.call(s, "POST", "/api/device-request", `{"name":"Test device"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	return b
}
func browserStatus(t *testing.T, s *Server, b *browserFixture) RegisteredDevice {
	t.Helper()
	w := b.call(s, "GET", "/api/device-status", "")
	var d RegisteredDevice
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if d.TokenHash != "" || d.DAVHash != "" || len(d.Grants) != 0 {
		t.Fatal("private credentials leaked")
	}
	return d
}
func assignDevice(t *testing.T, s *Server, id, status string, grants map[string]string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"id": id, "status": status, "grants": grants})
	w := request(s, true, "PUT", "/api/registrations", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestDeviceApprovalIsolationPersistenceAndDAV(t *testing.T) {
	s := setupMedia(t)
	s.cfg.Roots = append(s.cfg.Roots, Root{ID: "other", Name: "Other", Path: t.TempDir()})
	os.WriteFile(filepath.Join(s.cfg.Roots[1].Path, "secret.txt"), []byte("private"), 0600)
	a := loginBrowser(t, s)
	d := browserStatus(t, s, a)
	if d.Status != "pending" {
		t.Fatal("auto-approved")
	}
	if w := a.call(s, "GET", "/api/info", ""); strings.Contains(w.Body.String(), "내 서재") || strings.Contains(w.Body.String(), "Other") {
		t.Fatal("pending folder names leaked")
	}
	for _, path := range []string{"/api/list?root=test", "/api/search?root=test&q=match", "/api/file?root=test&path=private.txt", "/api/thumb?root=test&path=match.cbz", "/api/page?root=test&path=match.cbz&page=0", "/api/favorites", "/api/control", "/api/registrations"} {
		if w := a.call(s, "GET", path, ""); w.Code != 403 {
			t.Fatal("pending bypass", path, w.Code)
		}
	}
	if w := a.call(s, "POST", "/api/device-request", `{"name":"Android phone"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	b := loginBrowser(t, s)
	second := browserStatus(t, s, b)
	if second.ID == d.ID {
		t.Fatal("same IP or UA merged devices")
	}
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "visible"})
	if w := a.call(s, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 200 {
		t.Fatal("approved access", w.Body.String())
	}
	if w := a.call(s, "GET", "/api/file?root=other&path=secret.txt", ""); w.Code != 404 {
		t.Fatal("unassigned folder accessible")
	}
	if w := b.call(s, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 403 {
		t.Fatal("second browser inherited approval")
	}
	if w := a.call(s, "PUT", "/api/registrations", `{}`); w.Code != 403 {
		t.Fatal("self approval")
	}
	cookie := b.cookies["media_device"]
	b.cookies["media_device"] = a.cookies["media_device"]
	if w := b.call(s, "GET", "/api/info", ""); w.Code != 401 {
		t.Fatal("session and device mismatch accepted")
	}
	b.cookies["media_device"] = cookie
	w := a.call(s, "POST", "/api/device-dav", `{}`)
	var dav map[string]string
	json.Unmarshal(w.Body.Bytes(), &dav)
	if w.Code != 200 || dav["password"] == "" {
		t.Fatal(w.Body.String())
	}
	davCall := func(user, password, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost:8787"+path, nil)
		r.SetBasicAuth(user, password)
		rec := httptest.NewRecorder()
		s.handler(false).ServeHTTP(rec, r)
		return rec
	}
	if w := davCall("media", "test-password", "/dav/test/private.txt"); w.Code != 401 {
		t.Fatal("legacy DAV bypass")
	}
	if w := davCall(dav["username"], dav["password"], "/dav/test/private.txt"); w.Code != 200 {
		t.Fatal("device DAV failed", w.Code, w.Body.String())
	}
	if w := davCall(dav["username"], dav["password"], "/dav/other/secret.txt"); w.Code != 404 {
		t.Fatal("DAV unassigned folder")
	}
	saved, _ := os.ReadFile(s.configPath)
	if strings.Contains(string(saved), a.cookies["media_device"].Value) || strings.Contains(string(saved), dav["password"]) {
		t.Fatal("raw device secret persisted")
	}
	restart := testServer(t)
	restart.configPath = s.configPath
	if json.Unmarshal(saved, &restart.cfg) != nil {
		t.Fatal("config reload")
	}
	delete(a.cookies, "media_session")
	if w := a.call(restart, "POST", "/api/login", `{"password":"test-password"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if browserStatus(t, restart, a).ID != d.ID {
		t.Fatal("device identity lost")
	}
	if w := a.call(restart, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 200 {
		t.Fatal("approval not persisted")
	}
	r := restart.withPolicy(withDevice(httptest.NewRequest("GET", "http://localhost", nil), d.ID), false)
	gate := restart.guardDevice(httptest.NewRecorder(), r)
	assignDevice(t, restart, d.ID, "blocked", map[string]string{})
	if _, err := gate.Write([]byte("private")); err == nil {
		t.Fatal("revoked active stream continued")
	}
	if w := a.call(restart, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 401 {
		t.Fatal("revoked browser allowed")
	}
	if w := a.call(restart, "POST", "/api/device-request", `{"name":"retry"}`); w.Code != 401 {
		t.Fatal("blocked device reset itself")
	}
	delete(a.cookies, "media_device")
	if w := a.call(restart, "POST", "/api/login", `{"password":"test-password"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if nd := browserStatus(t, restart, a); nd.ID == d.ID || nd.Status != "draft" {
		t.Fatal("cookie clear reused approval")
	}
	assignDevice(t, s, d.ID, "blocked", map[string]string{})
	if w := davCall(dav["username"], dav["password"], "/dav/test/private.txt"); w.Code != 401 {
		t.Fatal("revoked DAV survived")
	}
}
func TestDeviceNestedFoldersAndIndexedSearch(t *testing.T) {
	s := setupMedia(t)
	s.cfg.Roots = append(s.cfg.Roots, Root{ID: "child", Name: "Nested", Path: filepath.Join(s.cfg.Roots[0].Path, "nested")})
	x := readyIndex(t, s)
	_ = x
	defer s.index.Close()
	a := loginBrowser(t, s)
	id := browserStatus(t, s, a).ID
	assignDevice(t, s, id, "approved", map[string]string{"test": "visible"})
	for _, path := range []string{"/api/list?root=test", "/api/search?root=test&q=match"} {
		w := a.call(s, "GET", path, "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "nested") {
			t.Fatal("unassigned nested folder leaked", path, w.Body.String())
		}
	}
	assignDevice(t, s, id, "approved", map[string]string{"child": "visible"})
	if w := a.call(s, "GET", "/api/file?root=child&path=Match.mp4", ""); w.Code != 200 {
		t.Fatal("explicit child grant failed", w.Body.String())
	}
	if w := a.call(s, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 404 {
		t.Fatal("parent grant expanded")
	}
	assignDevice(t, s, id, "approved", map[string]string{"child": "hidden"})
	if w := a.call(s, "GET", "/api/info", ""); strings.Contains(w.Body.String(), "Nested") {
		t.Fatal("hidden child listed")
	}
	if w := a.call(s, "GET", "/api/file?root=child&path=Match.mp4", ""); w.Code != 200 {
		t.Fatal("hidden direct access")
	}
	request(s, true, "PUT", "/api/roots", `{"id":"test","access":"denied"}`)
	if w := a.call(s, "GET", "/api/file?root=child&path=Match.mp4", ""); w.Code != 404 {
		t.Fatal("global deny overridden")
	}
}
