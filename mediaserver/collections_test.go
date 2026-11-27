package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
)

func TestGroupTreeMigrationCyclesAndMoves(t *testing.T) {
	s := setupMedia(t)
	s.cfg.FavoriteSchema = 1
	s.cfg.FavoriteGroups = []FavoriteGroup{{ID: "a", Name: "A", Color: "#123456"}, {ID: "b", Name: "B", Color: "#123456"}}
	s.cfg.FavoriteFolders = []FavoriteFolder{{ID: "old", Name: "Old", Color: "#654321", Groups: []string{"a"}}}
	s.cfg.Favorites = []Favorite{{Group: "a", Root: "test", Path: "private.txt"}}
	if !s.migrateFavoritesLocked() || s.migrateFavoritesLocked() {
		t.Fatal("migration must run once")
	}
	if s.groupLocked("a").Parent != "category-old" || len(s.cfg.FavoriteFolders) != 0 || len(s.cfg.Favorites) != 1 {
		t.Fatal("migration lost hierarchy or favorites")
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(s.configPath)
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil || cfg.FavoriteSchema != 2 || cfg.FavoriteGroups[0].Parent != "category-old" {
		t.Fatal("hierarchy not persisted")
	}
	cases := []struct {
		id, parent, from string
		code             int
	}{{"category-old", "a", "", 400}, {"a", "a", "", 400}, {"a", "missing", "", 400}, {"a", "b", "", 409}, {"a", "b", "stale", 409}, {"a", "b", "category-old", 200}}
	for _, c := range cases {
		body, _ := json.Marshal(map[string]string{"id": c.id, "name": "Name", "parent": c.parent, "moveFrom": c.from})
		w := request(s, true, "PUT", "/api/favorite-groups", string(body))
		if w.Code != c.code {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	body, _ := json.Marshal(map[string]string{"id": "b", "parent": "a"})
	if w := request(s, true, "DELETE", "/api/favorite-groups", string(body)); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if s.groupLocked("a").Parent != "" || len(s.cfg.Favorites) != 1 {
		t.Fatal("delete must promote children and preserve their favorites")
	}
}
func TestCustomThumbnailPermissionsReplacementAndRemoval(t *testing.T) {
	s := setupMedia(t)
	body, _ := json.Marshal(Favorite{Root: "test", Path: "private.txt"})
	if w := request(s, true, "POST", "/api/favorites", string(body)); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 20)))
	path := "/api/custom-thumbnail?root=test&path=private.txt"
	b := loginBrowser(t, s)
	d := browserStatus(t, s, b)
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "visible"})
	if w := b.call(s, "POST", path, buf.String()); w.Code != 403 {
		t.Fatal("missing edit permission accepted", w.Code)
	}
	setUserPermissions(t, s, d.ID, map[string]bool{"favorites": true})
	for i := 0; i < 2; i++ {
		if w := b.call(s, "POST", path, buf.String()); w.Code != 200 {
			t.Fatal("upload/replace", w.Code, w.Body.String())
		}
	}
	w := b.call(s, "GET", path, "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/jpeg") {
		t.Fatal("thumbnail not served as JPEG", w.Code)
	}
	if _, _, err := image.Decode(bytes.NewReader(w.Body.Bytes())); err != nil {
		t.Fatal(err)
	}
	if w := b.call(s, "POST", path, "<svg></svg>"); w.Code != 400 {
		t.Fatal("non-raster accepted")
	}
	if w := b.call(s, "POST", path, strings.Repeat("x", 5*1024*1024+1)); w.Code != 413 {
		t.Fatal("oversized accepted", w.Code)
	}
	if w := b.call(s, "POST", path, buf.String()); w.Code != 200 {
		t.Fatal("upload did not recover after failed attempts", w.Code, w.Body.String())
	}
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "denied"})
	if w := b.call(s, "GET", path, ""); w.Code == 200 {
		t.Fatal("thumbnail permission leak")
	}
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "visible"})
	if w := b.call(s, "DELETE", path, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := b.call(s, "GET", path, ""); w.Code != 404 {
		t.Fatal("deleted thumbnail remains")
	}
	if w := b.call(s, "POST", "/api/custom-thumbnail?root=test&path=nested/Match.mp4", buf.String()); w.Code != 404 {
		t.Fatal("non-favorite accepted")
	}
}
func TestPhysicalPathsOnlyForAllowedRoots(t *testing.T) {
	s := setupMedia(t)
	b := loginBrowser(t, s)
	d := browserStatus(t, s, b)
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "visible"})
	var info struct{ Roots []Root }
	w := b.call(s, "GET", "/api/info", "")
	if json.Unmarshal(w.Body.Bytes(), &info) != nil || len(info.Roots) != 1 || info.Roots[0].Path != s.cfg.Roots[0].Path {
		t.Fatal("physical path missing")
	}
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "denied"})
	w = b.call(s, "GET", "/api/info", "")
	json.Unmarshal(w.Body.Bytes(), &info)
	if len(info.Roots) != 0 {
		t.Fatal("denied root leaked")
	}
}
