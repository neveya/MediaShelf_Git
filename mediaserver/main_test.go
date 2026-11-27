package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{configPath: filepath.Join(t.TempDir(), "config.json"), cfg: Config{PasswordHash: hash("test-password")}, sessions: map[string]*Session{}, attempts: map[string]Attempt{}}
	s.sessions["admin"] = &Session{ID: "admin", Admin: true, Expires: time.Now().Add(time.Hour)}
	s.sessions["user"] = &Session{ID: "user", DeviceID: "fixture", Expires: time.Now().Add(time.Hour)}
	return s
}
func fixtureDevice(s *Server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deviceLocked("fixture")
	if d == nil {
		s.cfg.RegisteredDevices = append(s.cfg.RegisteredDevices, RegisteredDevice{ID: "fixture", Name: "Fixture", Status: "approved", TokenHash: hash("fixture-token"), DAVHash: hash("test-password"), Version: 1})
		d = s.deviceLocked("fixture")
	}
	d.Grants = map[string]string{}
	for _, root := range s.cfg.Roots {
		d.Grants[root.ID] = "visible"
	}
}
func request(s *Server, admin bool, method, path, body string) *httptest.ResponseRecorder {
	fixtureDevice(s)
	// Legacy fixture has favorite-item editing only where that test requests it.
	s.deviceLocked("fixture").Permissions = map[string]bool{"favorites": strings.HasPrefix(path, "/api/favorites") || strings.HasPrefix(path, "/api/favorite-history")}
	r := httptest.NewRequest(method, "http://127.0.0.1:8788"+path, strings.NewReader(body))
	r.Header.Set("X-Media-Request", "1")
	name, val := "media_session", "user"
	if admin {
		name, val = "media_admin", "admin"
	}
	r.AddCookie(&http.Cookie{Name: name, Value: val})
	r.AddCookie(&http.Cookie{Name: "media_device", Value: "fixture-token"})
	w := httptest.NewRecorder()
	s.handler(admin).ServeHTTP(w, r)
	return w
}
func TestFolderLifecycleAndBoundary(t *testing.T) {
	s := testServer(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "clip.mp4"), []byte("0123456789"), 0600)
	b, _ := json.Marshal(Root{Path: dir, Name: "test"})
	w := request(s, true, "POST", "/api/roots", string(b))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := s.cfg.Roots[0].ID
	q := "?root=" + id + "&path="
	if w = request(s, false, "GET", "/api/list"+q, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "clip.mp4") {
		t.Fatal(w.Body.String())
	}
	if w = request(s, false, "GET", "/api/file"+q+url.QueryEscape("../secret.mp4"), ""); w.Code != 404 {
		t.Fatal("traversal allowed")
	}
	if w = request(s, false, "POST", "/api/roots", string(b)); w.Code != 403 {
		t.Fatal("remote mutation allowed")
	}
	if w = request(s, true, "DELETE", "/api/roots", `{"id":"`+id+`"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = request(s, false, "GET", "/api/list"+q, ""); w.Code != 404 {
		t.Fatal("removed root accessible")
	}
	if _, e := os.Stat(filepath.Join(dir, "clip.mp4")); e != nil {
		t.Fatal("original modified")
	}
}
func TestRangeAndCBZ(t *testing.T) {
	s := testServer(t)
	dir := t.TempDir()
	s.cfg.Roots = []Root{{ID: "root", Path: dir}}
	os.WriteFile(filepath.Join(dir, "clip.mp4"), []byte("0123456789"), 0600)
	r := httptest.NewRequest("GET", "http://localhost/api/file?root=root&path=clip.mp4", nil)
	r.AddCookie(&http.Cookie{Name: "media_session", Value: "user"})
	fixtureDevice(s)
	r.AddCookie(&http.Cookie{Name: "media_device", Value: "fixture-token"})
	r.Header.Set("Range", "bytes=3-6")
	w := httptest.NewRecorder()
	s.handler(false).ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "3456" {
		t.Fatal(w.Code, w.Body.String())
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range []string{"10.jpg", "2.jpg", "1.jpg"} {
		f, _ := z.Create(name)
		f.Write([]byte(name))
	}
	z.Close()
	os.WriteFile(filepath.Join(dir, "book.cbz"), buf.Bytes(), 0600)
	w = request(s, false, "GET", "/api/comic?root=root&path=book.cbz", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"pages":3`) {
		t.Fatal(w.Body.String())
	}
	w = request(s, false, "GET", "/api/page?root=root&path=book.cbz&page=1", "")
	if w.Body.String() != "2.jpg" {
		t.Fatal("natural sorting", w.Body.String())
	}
}
func TestAuthAndCSRF(t *testing.T) {
	s := testServer(t)
	r := httptest.NewRequest("GET", "http://localhost/api/info", nil)
	w := httptest.NewRecorder()
	s.handler(false).ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("unauthenticated access")
	}
	w = request(s, false, "POST", "/api/login", `{"password":"test-password"}`)
	if w.Code != 200 || len(w.Result().Cookies()) != 2 {
		t.Fatal("login failed")
	}
	r = httptest.NewRequest("POST", "http://127.0.0.1:8788/api/revoke", strings.NewReader(`{"id":"user"}`))
	r.Header.Set("Origin", "http://evil.example")
	r.Header.Set("X-Media-Request", "1")
	r.AddCookie(&http.Cookie{Name: "media_admin", Value: "admin"})
	w = httptest.NewRecorder()
	s.handler(true).ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross origin accepted")
	}
	r = httptest.NewRequest("GET", "http://evil.example:8788/api/info", nil)
	r.AddCookie(&http.Cookie{Name: "media_admin", Value: "admin"})
	w = httptest.NewRecorder()
	s.handler(true).ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("admin host not checked")
	}
	w = request(s, true, "POST", "/api/revoke", `{"id":"user"}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = request(s, false, "GET", "/api/info", "")
	if w.Code != 401 {
		t.Fatal("revocation failed")
	}
}
