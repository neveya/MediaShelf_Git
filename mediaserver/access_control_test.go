package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFolderPermissionsAcrossAPIs(t *testing.T) {
	s := setupMedia(t)
	base := s.cfg.Roots[0].Path
	s.cfg.Roots = append(s.cfg.Roots, Root{ID: "child", Name: "private-child", Path: filepath.Join(base, "nested")})
	s.cfg.Favorites = []Favorite{{Root: "test", Path: "nested/Match.mp4"}}
	x := readyIndex(t, s)
	_ = x
	defer s.index.Close()
	set := func(access string) {
		t.Helper()
		w := request(s, true, "PUT", "/api/roots", `{"id":"child","access":"`+access+`"}`)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	if w := request(s, false, "PUT", "/api/roots", `{"id":"child","access":"denied"}`); w.Code != 403 {
		t.Fatal("public permissions change")
	}
	set("hidden")
	for _, path := range []string{"/api/info", "/api/list?root=test", "/api/search?root=test&q=match", "/api/favorites"} {
		w := request(s, false, "GET", path, "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "private-child") || strings.Contains(w.Body.String(), "nested") {
			t.Fatal("hidden metadata", path, w.Code, w.Body.String())
		}
	}
	if w := request(s, false, "GET", "/api/file?root=child&path=Match.mp4", ""); w.Code != 200 {
		t.Fatal("hidden direct access should work")
	}
	if w := davRequest(s, "PROPFIND", "/dav/", "1", "test-password"); strings.Contains(w.Body.String(), "private-child") {
		t.Fatal("DAV hidden root")
	}
	set("denied")
	for _, rootPath := range []string{"root=child&path=Match.mp4", "root=test&path=nested/Match.mp4"} {
		for _, endpoint := range []string{"file", "thumb", "comic", "page"} {
			w := request(s, false, "GET", "/api/"+endpoint+"?"+rootPath, "")
			if w.Code != 404 {
				t.Fatal("denied endpoint", endpoint, w.Code)
			}
		}
	}
	if w := request(s, false, "GET", "/api/list?root=child", ""); w.Code != 404 {
		t.Fatal("denied listing")
	}
	if w := request(s, false, "GET", "/api/search?root=child&q=Match", ""); w.Code != 404 {
		t.Fatal("denied search")
	}
	for _, path := range []string{"/dav/child/Match.mp4", "/dav/test/nested/Match.mp4"} {
		if w := davRequest(s, "GET", path, "", "test-password"); w.Code != 404 {
			t.Fatal("DAV overlap bypass", w.Code)
		}
	}
	if w := request(s, true, "GET", "/api/file?root=child&path=Match.mp4", ""); w.Code != 200 {
		t.Fatal("local admin denied")
	}
	if w := request(s, true, "GET", "/api/favorites", ""); !strings.Contains(w.Body.String(), "nested/Match.mp4") {
		t.Fatal("local admin favorites")
	}
	set("visible")
	if w := request(s, false, "GET", "/api/file?root=child&path=Match.mp4", ""); w.Code != 200 {
		t.Fatal("permission restore")
	}
	if w := request(s, true, "PUT", "/api/roots", `{"id":"child","access":"oops"}`); w.Code != 400 {
		t.Fatal("invalid permission")
	}
	w := request(s, true, "PUT", "/api/roots", `{"id":"test","indexDisabled":true}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	eventually(t, func() bool { return s.index.get("test") == nil })
	if w := request(s, false, "GET", "/api/search?root=test&q=match", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Match.mp4") || strings.Contains(w.Body.String(), `"source":"index"`) {
		t.Fatal("index disabled fallback", w.Body.String())
	}
	b, e := os.ReadFile(s.configPath)
	if e != nil {
		t.Fatal(e)
	}
	var cfg Config
	if json.Unmarshal(b, &cfg) != nil || !cfg.Roots[0].IndexDisabled {
		t.Fatal("settings persistence")
	}
}
func TestRemotePauseResumeAndStreamGate(t *testing.T) {
	s := setupMedia(t)
	if w := request(s, false, "POST", "/api/control", `{"paused":true,"password":"owner-password"}`); w.Code != 403 {
		t.Fatal("remote control default")
	}
	if w := request(s, false, "POST", "/api/control-settings", `{"enabled":true,"password":"owner-password"}`); w.Code != 403 {
		t.Fatal("public configuration")
	}
	if w := request(s, true, "POST", "/api/control-settings", `{"enabled":true}`); w.Code != 400 {
		t.Fatal("missing control password")
	}
	if w := request(s, true, "POST", "/api/control-settings", `{"enabled":true,"password":"owner-password"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := request(s, false, "POST", "/api/control", `{"paused":true,"password":"test-password"}`); w.Code != 403 {
		t.Fatal("login password accepted for control")
	}
	if w := request(s, false, "POST", "/api/control", `{"paused":true,"password":"owner-password"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for _, path := range []string{"/api/file?root=test&path=private.txt", "/api/list?root=test", "/api/search?root=test&q=match", "/api/favorites", "/api/thumb?root=test&path=match.cbz"} {
		if w := request(s, false, "GET", path, ""); w.Code != 503 {
			t.Fatal("pause gate", path, w.Code)
		}
	}
	if w := davRequest(s, "GET", "/dav/test/private.txt", "", "test-password"); w.Code != 503 {
		t.Fatal("DAV pause")
	}
	if w := request(s, false, "GET", "/api/info", ""); w.Code != 200 || strings.Contains(w.Body.String(), "내 서재") {
		t.Fatal("paused info")
	}
	if w := request(s, false, "GET", "/api/control", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"paused":true`) {
		t.Fatal("control unreachable while paused")
	}
	if w := request(s, true, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 200 {
		t.Fatal("admin recovery access")
	}
	recorder := httptest.NewRecorder()
	gate := pauseWriter{recorder, s}
	if n, err := gate.Write([]byte("secret")); n != 0 || err == nil {
		t.Fatal("active stream not gated")
	}
	if w := request(s, false, "POST", "/api/control", `{"paused":false,"password":"owner-password"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := request(s, false, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 200 {
		t.Fatal("resume failed")
	}
	b, _ := os.ReadFile(s.configPath)
	if strings.Contains(string(b), "owner-password") {
		t.Fatal("plaintext secret persisted")
	}
	if w := request(s, true, "POST", "/api/control-settings", `{"enabled":false}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := request(s, true, "POST", "/api/control", `{"paused":true}`); w.Code != 200 {
		t.Fatal("local pause should not need remote enable")
	}
	if w := request(s, true, "POST", "/api/control", `{"paused":false}`); w.Code != 200 {
		t.Fatal("local recovery")
	}
}
