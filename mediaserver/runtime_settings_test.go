package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRuntimeSettingsAndPorts(t *testing.T) {
	s := testServer(t)
	s.port = 8787
	s.adminPort = 8788
	for _, body := range []string{`{"port":0,"adminPort":8788}`, `{"port":8787,"adminPort":8787}`, `{"port":65536,"adminPort":8788}`, `{"port":8787,"adminPort":8788,"iconPath":"relative.ico"}`} {
		if w := request(s, true, "POST", "/api/runtime-settings", body); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := request(s, false, "POST", "/api/runtime-settings", `{"port":9897,"adminPort":9898}`); w.Code != 403 {
		t.Fatal("public settings allowed")
	}
	if w := request(s, true, "POST", "/api/runtime-settings", `{"port":9897,"adminPort":9898}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	b, _ := os.ReadFile(s.configPath)
	var saved Config
	json.Unmarshal(b, &saved)
	if saved.Port != 9897 || saved.AdminPort != 9898 || s.port != 8787 {
		t.Fatal("settings persistence/active port")
	}
	if w := request(s, true, "GET", "/api/runtime-settings", ""); !strings.Contains(w.Body.String(), `"activeAdminPort":8788`) {
		t.Fatal(w.Body.String())
	}
	s.configPath = "missing-directory/config.json"
	if w := request(s, true, "POST", "/api/runtime-settings", `{"port":7777,"adminPort":7778}`); w.Code != 500 || s.cfg.Port != 9897 {
		t.Fatal("save rollback")
	}
}
func TestRevokeAllKeepsAdminAndGrants(t *testing.T) {
	s := testServer(t)
	fixtureDevice(s)
	s.sessions["admin2"] = &Session{ID: "admin2", Admin: true, Expires: time.Now().Add(time.Hour)}
	s.sessions["dav"] = &Session{ID: "dav", DeviceID: "fixture", Protocol: "WebDAV", Expires: time.Now().Add(time.Hour)}
	d := s.deviceLocked("fixture")
	d.Grants = map[string]string{"r": "hidden"}
	version := d.Version
	writer := &deviceWriter{httptest.NewRecorder(), s, "fixture", version}
	if w := request(s, false, "POST", "/api/revoke-all", `{}`); w.Code != 403 {
		t.Fatal("public revoke allowed")
	}
	// Request helper restores fixture grants, so set them immediately before action.
	d.Grants = map[string]string{"r": "hidden"}
	r := httptest.NewRequest("POST", "http://localhost:8788/api/revoke-all", strings.NewReader("{}"))
	r.Header.Set("X-Media-Request", "1")
	r.AddCookie(&http.Cookie{Name: "media_admin", Value: "admin"})
	w := httptest.NewRecorder()
	s.handler(true).ServeHTTP(w, r)
	if w.Code != 200 || len(s.sessions) != 2 || s.sessions["admin"] == nil || s.sessions["admin2"] == nil {
		t.Fatal(w.Code, w.Body.String(), s.sessions)
	}
	if d.DAVHash != "" || d.Status != "approved" || d.Grants["r"] != "hidden" || writer.valid() {
		t.Fatal("credentials/grants/stream revocation")
	}
	if w := request(s, false, "GET", "/api/info", ""); w.Code != 401 {
		t.Fatal("old browser session survived")
	}
	b, _ := os.ReadFile(s.configPath)
	var cfg Config
	json.Unmarshal(b, &cfg)
	if cfg.RegisteredDevices[0].DAVHash != "" {
		t.Fatal("DAV revocation not persisted")
	}
}
