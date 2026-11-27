package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFavoriteGroupsMigrationRestoreAndIsolation(t *testing.T) {
	s := setupMedia(t)
	s.cfg.Favorites = []Favorite{{Root: "test", Path: "match.cbz"}}
	if !s.migrateFavoritesLocked() || len(s.cfg.FavoriteGroups) != 1 || s.cfg.FavoriteGroups[0].Name != "그룹1" {
		t.Fatal("migration")
	}
	first := s.cfg.FavoriteGroups[0].ID
	if s.cfg.Favorites[0].Group != first || s.migrateFavoritesLocked() {
		t.Fatal("idempotent migration")
	}
	w := request(s, true, "POST", "/api/favorite-groups", `{"name":"음악","color":"#ff8000"}`)
	var g FavoriteGroup
	json.Unmarshal(w.Body.Bytes(), &g)
	if w.Code != 200 || g.ID == "" {
		t.Fatal(w.Body.String())
	}
	body := `{"group":"` + g.ID + `","root":"test","path":"match.cbz"}`
	for i := 0; i < 2; i++ {
		if w = request(s, false, "POST", "/api/favorites", body); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	if len(s.cfg.Favorites) != 2 || len(s.cfg.FavoriteHistory) != 1 {
		t.Fatal("per-group dedup")
	}
	if w = request(s, false, "POST", "/api/favorites", `{"group":"`+g.ID+`","root":"test","path":"nested"}`); w.Code != 200 {
		t.Fatal("folder favorite", w.Body.String())
	}
	if w = request(s, false, "POST", "/api/favorite-groups", `{"name":"denied"}`); w.Code != 403 {
		t.Fatal("public group administration")
	}
	if w = request(s, true, "PUT", "/api/favorite-groups", `{"id":"`+g.ID+`","name":"새 이름","color":"#112233"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = request(s, true, "DELETE", "/api/favorites", body); w.Code != 200 || len(s.cfg.Favorites) != 2 {
		t.Fatal("group deletion", w.Body.String())
	}
	var event FavoriteEvent
	for _, e := range s.cfg.FavoriteHistory {
		if e.Action == "delete" && e.Favorite.Path == "match.cbz" {
			event = e
			break
		}
	}
	if event.GroupName != "새 이름" {
		t.Fatal("snapshot group name")
	}
	denied := loginBrowser(t, s)
	id := browserStatus(t, s, denied).ID
	assignDevice(t, s, id, "approved", map[string]string{})
	s.deviceLocked(id).Permissions = map[string]bool{"favorites": true}
	if w = denied.call(s, "GET", "/api/favorite-history", ""); w.Code != 200 || strings.Contains(w.Body.String(), "match.cbz") {
		t.Fatal("history leaked", w.Body.String())
	}
	if w = denied.call(s, "POST", "/api/favorite-history", `{"id":"`+event.ID+`"}`); w.Code != 404 {
		t.Fatal("restore bypass")
	}
	if w = request(s, true, "POST", "/api/favorite-history", `{"id":"`+event.ID+`"}`); w.Code != 200 || len(s.cfg.Favorites) != 3 || s.groupLocked(g.ID) == nil {
		t.Fatal("restore group", w.Body.String())
	}
	if s.groupLocked(g.ID).Color != "#112233" {
		t.Fatal("restored color")
	}
	b, _ := os.ReadFile(s.configPath)
	var cfg Config
	json.Unmarshal(b, &cfg)
	if len(cfg.FavoriteGroups) != 2 || len(cfg.Favorites) != 3 {
		t.Fatal("persisted")
	}
	s.cfg.FavoriteHistory = append(s.cfg.FavoriteHistory, FavoriteEvent{ID: "expired", At: time.Now().Add(-31 * 24 * time.Hour), Action: "delete", Favorite: Favorite{Group: g.ID, Root: "test", Path: "private.txt"}})
	if w = request(s, true, "POST", "/api/favorite-history", `{"id":"expired"}`); w.Code != 404 {
		t.Fatal("expired restored")
	}
	old := len(s.cfg.Favorites)
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	if w = request(s, true, "DELETE", "/api/favorite-groups", `{"id":"`+g.ID+`"}`); w.Code != 500 || len(s.cfg.Favorites) != old || s.groupLocked(g.ID) == nil {
		t.Fatal("transaction rollback")
	}
}
func TestAppearanceValidationAndPersistence(t *testing.T) {
	s := testServer(t)
	a := defaultAppearance()
	a.Extensions["flv"] = "video"
	a.Extensions["cbz"] = "archive"
	a.Colors["video"] = "#aa0000"
	b, _ := json.Marshal(a)
	if w := request(s, false, "POST", "/api/appearance", string(b)); w.Code != 403 {
		t.Fatal("public appearance write")
	}
	if w := request(s, true, "POST", "/api/appearance", string(b)); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if kind("test.cbz") != "comic" || s.cfg.Appearance.Extensions["cbz"] != "archive" {
		t.Fatal("presentation changed playback")
	}
	if w := request(s, false, "GET", "/api/appearance", ""); !strings.Contains(w.Body.String(), "#aa0000") {
		t.Fatal("not shared")
	}
	a.Extensions["bad/ext"] = "video"
	b, _ = json.Marshal(a)
	if w := request(s, true, "POST", "/api/appearance", string(b)); w.Code != 400 {
		t.Fatal("bad extension accepted")
	}
	delete(a.Extensions, "bad/ext")
	a.Colors["video"] = "url(x)"
	b, _ = json.Marshal(a)
	if w := request(s, true, "POST", "/api/appearance", string(b)); w.Code != 400 {
		t.Fatal("bad color accepted")
	}
}
func TestFavoriteHistoryBound(t *testing.T) {
	s := testServer(t)
	s.defaultGroupLocked()
	for i := 0; i < 1005; i++ {
		s.logFavoriteLocked("add", Favorite{Group: s.cfg.FavoriteGroups[0].ID, Root: "r", Path: "a"})
	}
	if len(s.cfg.FavoriteHistory) != 1000 {
		t.Fatal(len(s.cfg.FavoriteHistory))
	}
}
