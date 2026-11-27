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

func setUserPermissions(t *testing.T, s *Server, id string, permissions map[string]bool) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"id": id, "permissions": permissions})
	w := request(s, true, "PUT", "/api/registrations", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestNamedRequestAliasRenameAndDeletion(t *testing.T) {
	s := setupMedia(t)
	b := &browserFixture{map[string]*http.Cookie{}}
	if w := b.call(s, "POST", "/api/login", `{"password":"test-password"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	d := browserStatus(t, s, b)
	if d.Status != "draft" || d.Name != "" {
		t.Fatal("request sent before naming")
	}
	if w := request(s, true, "GET", "/api/registrations", ""); strings.Contains(w.Body.String(), d.ID) {
		t.Fatal("draft in approval inbox")
	}
	for _, name := range []string{"", "   ", "bad\nname"} {
		body, _ := json.Marshal(map[string]string{"name": name})
		if w := b.call(s, "POST", "/api/device-request", string(body)); w.Code != 400 {
			t.Fatal("invalid name accepted")
		}
	}
	if w := b.call(s, "POST", "/api/device-request", `{"name":"Phone"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := request(s, true, "GET", "/api/registrations", ""); !strings.Contains(w.Body.String(), d.ID) {
		t.Fatal("named request missing")
	}
	if w := request(s, true, "PUT", "/api/registrations", `{"id":"`+d.ID+`","alias":"Family phone"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "visible"})
	if w := b.call(s, "POST", "/api/device-request", `{"name":"My phone","alias":"spoof","permissions":{"sessions":true}}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	now := s.deviceLocked(d.ID)
	if now.Name != "My phone" || now.Alias != "Family phone" || hasUserPermissions(now) {
		t.Fatal("rename changed admin fields")
	}
	req := s.withPolicy(withDevice(httptest.NewRequest("GET", "http://localhost", nil), d.ID), false)
	stream := s.guardDevice(httptest.NewRecorder(), req)
	if w := b.call(s, "POST", "/api/device-dav", `{}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	b.call(s, "POST", "/api/recent", `{"root":"test","path":"private.txt"}`)
	config := s.configPath
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	if w := request(s, true, "DELETE", "/api/registrations", `{"id":"`+d.ID+`"}`); w.Code != 500 || s.deviceLocked(d.ID) == nil {
		t.Fatal("failed delete not rolled back")
	}
	s.configPath = config
	if w := request(s, true, "DELETE", "/api/registrations", `{"id":"`+d.ID+`"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if s.deviceLocked(d.ID) != nil {
		t.Fatal("device retained")
	}
	for _, r := range s.cfg.Recent {
		if r.Device == d.ID {
			t.Fatal("recent retained")
		}
	}
	if _, err := stream.Write([]byte("secret")); err == nil {
		t.Fatal("deleted stream continues")
	}
	if w := b.call(s, "GET", "/api/info", ""); w.Code != 401 {
		t.Fatal("deleted session survives")
	}
	data, _ := os.ReadFile(config)
	if strings.Contains(string(data), d.ID) {
		t.Fatal("deleted identity persisted")
	}
	if w := b.call(s, "POST", "/api/login", `{"password":"test-password"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	fresh := browserStatus(t, s, b)
	if fresh.ID == d.ID || fresh.Status != "draft" {
		t.Fatal("automatic retry or approval reuse")
	}
	if w := b.call(s, "POST", "/api/device-request", `{"name":"Retry"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := request(s, true, "DELETE", "/api/registrations", `{"id":"`+fresh.ID+`"}`); w.Code != 200 || s.deviceLocked(fresh.ID) != nil {
		t.Fatal("rejected request retained")
	}
}
func TestDelegatedPermissionsAndIsolation(t *testing.T) {
	s := setupMedia(t)
	s.cfg.Roots = append(s.cfg.Roots, Root{ID: "other", Name: "Private", Path: t.TempDir()})
	a := loginBrowser(t, s)
	id := browserStatus(t, s, a).ID
	assignDevice(t, s, id, "approved", map[string]string{"test": "visible"})
	for _, route := range []string{"/api/registrations", "/api/devices", "/api/network", "/api/startup-settings", "/api/runtime-settings", "/api/index"} {
		if w := a.call(s, "GET", route, ""); w.Code != 403 {
			t.Fatal("unprivileged route", route, w.Code)
		}
	}
	setUserPermissions(t, s, id, map[string]bool{"renameRoots": true})
	if w := a.call(s, "PATCH", "/api/roots", `{"id":"test","name":"Renamed","path":"C:\\","access":"visible"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if s.cfg.Roots[0].Name != "Renamed" {
		t.Fatal("rename missing")
	}
	for _, body := range []string{`{"id":"other","name":"No"}`, `{"id":"unknown","name":"No"}`} {
		if w := a.call(s, "PATCH", "/api/roots", body); w.Code != 403 {
			t.Fatal("rename escaped access")
		}
	}
	if w := a.call(s, "PUT", "/api/roots", `{"id":"test","access":"denied"}`); w.Code != 403 {
		t.Fatal("rename implies config rights")
	}
	if w := a.call(s, "POST", "/api/favorite-groups", `{"name":"No"}`); w.Code != 403 {
		t.Fatal("ungranted favorites")
	}
	setUserPermissions(t, s, id, map[string]bool{"favorites": true})
	w := a.call(s, "POST", "/api/favorite-groups", `{"name":"Allowed"}`)
	var group FavoriteGroup
	json.Unmarshal(w.Body.Bytes(), &group)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = a.call(s, "POST", "/api/favorite-folders", `{"name":"Folder","groups":["`+group.ID+`"]}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = a.call(s, "POST", "/api/favorites", `{"root":"test","path":"private.txt","group":"`+group.ID+`"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = a.call(s, "POST", "/api/favorites", `{"root":"other","path":"secret.txt","group":"`+group.ID+`"}`); w.Code != 403 {
		t.Fatal("favorite permission expanded files")
	}
	b := loginBrowser(t, s)
	bid := browserStatus(t, s, b).ID
	setUserPermissions(t, s, id, map[string]bool{"approveDevices": true})
	if w = a.call(s, "PUT", "/api/registrations", `{"id":"`+bid+`","permissions":{"sessions":true}}`); w.Code != 403 {
		t.Fatal("delegated user privilege escalation")
	}
	if w = a.call(s, "PUT", "/api/registrations", `{"id":"`+id+`","grants":{"other":"visible"}}`); w.Code != 403 {
		t.Fatal("self grant escalation")
	}
	if w = a.call(s, "PUT", "/api/registrations", `{"id":"`+bid+`","grants":{"other":"visible"}}`); w.Code != 403 {
		t.Fatal("grant beyond own scope")
	}
	if w = a.call(s, "PUT", "/api/registrations", `{"id":"`+bid+`","grants":{"test":"visible"}}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = a.call(s, "PUT", "/api/registrations", `{"id":"`+bid+`","status":"approved"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = b.call(s, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 200 {
		t.Fatal("delegated approval unusable")
	}
	setUserPermissions(t, s, bid, map[string]bool{"favorites": true})
	if w = a.call(s, "DELETE", "/api/registrations", `{"id":"`+bid+`"}`); w.Code != 403 {
		t.Fatal("delegate deleted privileged device")
	}
	setUserPermissions(t, s, id, map[string]bool{"sessions": true})
	if w = a.call(s, "GET", "/api/devices", ""); w.Code != 200 || strings.Contains(w.Body.String(), `"admin":true`) {
		t.Fatal("admin session leaked")
	}
	if w = a.call(s, "POST", "/api/revoke", `{"id":"admin"}`); w.Code != 403 || s.sessions["admin"] == nil {
		t.Fatal("admin session revoked")
	}
	if w = a.call(s, "POST", "/api/revoke-all", `{}`); w.Code != 200 || s.sessions["admin"] == nil {
		t.Fatal("delegated revoke all")
	}
}
func TestDeviceRequestMigration(t *testing.T) {
	s := testServer(t)
	s.cfg.RegisteredDevices = []RegisteredDevice{{ID: "a", Name: "새 브라우저", Status: "pending"}, {ID: "b", Name: "Named", Status: "pending"}, {ID: "c", Name: "Approved", Status: "approved"}, {ID: "d", Status: "blocked"}}
	if !s.migrateDeviceRequests() {
		t.Fatal("no migration")
	}
	if s.deviceLocked("a").Status != "draft" || s.deviceLocked("b").Status != "pending" || s.deviceLocked("c").Status != "approved" || s.deviceLocked("d") != nil {
		t.Fatal("migration lost approved state")
	}
	if s.migrateDeviceRequests() {
		t.Fatal("migration not idempotent")
	}
}

func TestUserPermissionPersistenceAndRevoke(t *testing.T) {
	s := setupMedia(t)
	b := loginBrowser(t, s)
	id := browserStatus(t, s, b).ID
	if w := request(s, true, "PUT", "/api/registrations", `{"id":"`+id+`","grants":{"test":"visible"}}`); w.Code != 200 || s.deviceLocked(id).Status != "pending" {
		t.Fatal("folder permissions implicitly approved")
	}
	if w := request(s, true, "PUT", "/api/registrations", `{"id":"`+id+`","permissions":{"sessions":true}}`); w.Code != 400 {
		t.Fatal("unapproved user permissions")
	}
	assignDevice(t, s, id, "approved", map[string]string{"test": "visible"})
	setUserPermissions(t, s, id, map[string]bool{"sessions": true})
	if w := b.call(s, "GET", "/api/info", ""); !strings.Contains(w.Body.String(), `"sessions":true`) {
		t.Fatal("permissions absent from info")
	}
	saved, err := os.ReadFile(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if json.Unmarshal(saved, &cfg) != nil {
		t.Fatal("config")
	}
	found := false
	for _, d := range cfg.RegisteredDevices {
		if d.ID == id {
			found = d.Permissions["sessions"]
		}
	}
	if !found {
		t.Fatal("permissions not persisted")
	}
	original := s.configPath
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	if w := request(s, true, "PUT", "/api/registrations", `{"id":"`+id+`","permissions":{}}`); w.Code != 500 || !s.deviceLocked(id).Permissions["sessions"] {
		t.Fatal("permission rollback failed")
	}
	s.configPath = original
	if w := request(s, true, "PUT", "/api/registrations", `{"id":"`+id+`","permissions":{"admin":true}}`); w.Code != 400 {
		t.Fatal("unknown permission accepted")
	}
	setUserPermissions(t, s, id, map[string]bool{})
	if w := b.call(s, "GET", "/api/devices", ""); w.Code != 403 {
		t.Fatal("revoked permission still works")
	}
	if w := b.call(s, "GET", "/api/file?root=test&path=private.txt", ""); w.Code != 200 {
		t.Fatal("user permission revoke removed file access")
	}
}
