package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFavoriteImportExportAndAmbiguity(t *testing.T) {
	s := setupMedia(t)
	base := s.cfg.Roots[0].Path
	os.WriteFile(filepath.Join(base, "nested", "private.txt"), []byte("dup"), 0600)
	os.WriteFile(filepath.Join(base, "=formula.txt"), []byte("x"), 0600)
	input := filepath.Join(base, "match.cbz") + "\nprivate.txt\nmissing.cbz"
	payload, _ := json.Marshal(map[string]string{"text": input})
	w := request(s, true, "POST", "/api/favorites/preview", string(payload))
	var rows []importRow
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(rows[0].Candidates) != 1 || len(rows[1].Candidates) != 2 || len(rows[2].Candidates) != 0 {
		t.Fatal("candidate resolution", w.Body.String())
	}
	if len(s.cfg.Favorites) != 0 {
		t.Fatal("preview mutated favorites")
	}
	payload, _ = json.Marshal(map[string]any{"items": []Favorite{{Root: "test", Path: "match.cbz"}, {Root: "test", Path: "missing.txt"}}})
	if w = request(s, true, "POST", "/api/favorites/bulk", string(payload)); w.Code != 400 || len(s.cfg.Favorites) != 0 {
		t.Fatal("non-atomic import")
	}
	payload, _ = json.Marshal(map[string]any{"items": []Favorite{{Root: "test", Path: "match.cbz"}, {Root: "test", Path: "=formula.txt"}, {Root: "test", Path: "match.cbz"}}})
	if w = request(s, true, "POST", "/api/favorites/bulk", string(payload)); w.Code != 200 || len(s.cfg.Favorites) != 2 {
		t.Fatal(w.Body.String())
	}
	var second FavoriteGroup
	if w = request(s, true, "POST", "/api/favorite-groups", `{"name":"두번째 그룹","color":"#2462a5"}`); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &second) != nil {
		t.Fatal("create second group", w.Code, w.Body.String())
	}
	first := s.cfg.FavoriteGroups[0].ID
	payload, _ = json.Marshal(map[string]any{"groups": []string{first, second.ID}, "items": []Favorite{{Root: "test", Path: "match.cbz"}, {Root: "test", Path: "=formula.txt"}}})
	if w = request(s, false, "POST", "/api/favorites/bulk", string(payload)); w.Code != 200 || len(s.cfg.Favorites) != 4 {
		t.Fatal("multi-group batch should work for an approved favorites manager", w.Code, w.Body.String())
	}
	for _, f := range s.cfg.Favorites[2:] {
		if f.Group != second.ID {
			t.Fatal("batch group membership", f)
		}
	}
	payload, _ = json.Marshal(map[string]any{"groups": []string{second.ID}, "items": []Favorite{{Root: "missing-root", Path: "match.cbz"}}})
	if w = request(s, false, "POST", "/api/favorites/bulk", string(payload)); w.Code != 403 || len(s.cfg.Favorites) != 4 {
		t.Fatal("unauthorized batch path must be rejected atomically", w.Code, w.Body.String())
	}
	if w = request(s, false, "POST", "/api/favorites/preview", `{"text":"private.txt"}`); w.Code != 403 {
		t.Fatal("public batch access")
	}
	w = request(s, true, "GET", "/api/favorites/export", "")
	if !strings.Contains(w.Body.String(), "'=formula.txt") || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("CSV safety", w.Body.String())
	}
	parsed, e := parseFavoriteInput(w.Body.String())
	if e != nil || len(parsed) != 4 || parsed[1].Path != "=formula.txt" || parsed[3].Path != "=formula.txt" {
		t.Fatal("round trip", parsed, e)
	}
	parsed, e = parseFavoriteInput("\ufeff\"root\",\"path\"\n\"내 서재\",\"a,b.txt\"\n")
	if e != nil || len(parsed) != 1 || parsed[0].Root != "내 서재" || parsed[0].Path != "a,b.txt" {
		t.Fatal(parsed, e)
	}
	a := loginBrowser(t, s)
	id := browserStatus(t, s, a).ID
	assignDevice(t, s, id, "approved", map[string]string{})
	if w = a.call(s, "GET", "/api/favorites/export", ""); strings.Contains(w.Body.String(), "match.cbz") {
		t.Fatal("CSV unauthorized names")
	}
}
func TestRecentIsolationAndRevokedFolder(t *testing.T) {
	s := setupMedia(t)
	a := loginBrowser(t, s)
	b := loginBrowser(t, s)
	aid := browserStatus(t, s, a).ID
	bid := browserStatus(t, s, b).ID
	assignDevice(t, s, aid, "approved", map[string]string{"test": "visible"})
	assignDevice(t, s, bid, "approved", map[string]string{"test": "visible"})
	if w := a.call(s, "POST", "/api/recent", `{"root":"test","path":"private.txt"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	a.call(s, "POST", "/api/recent", `{"root":"test","path":"private.txt"}`)
	if len(s.cfg.Recent) != 1 {
		t.Fatal("duplicate recent")
	}
	if w := a.call(s, "GET", "/api/recent", ""); !strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal(w.Body.String())
	}
	if w := b.call(s, "GET", "/api/recent", ""); strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("other device history leaked")
	}
	if w := request(s, true, "GET", "/api/recent", ""); strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("admin history mixed")
	}
	assignDevice(t, s, aid, "approved", map[string]string{})
	if w := a.call(s, "GET", "/api/recent", ""); strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("revoked history leaked")
	}
	if w := a.call(s, "POST", "/api/recent", `{"root":"test","path":"private.txt"}`); w.Code != 404 {
		t.Fatal("unauthorized history creation")
	}
	data, _ := os.ReadFile(s.configPath)
	var cfg Config
	json.Unmarshal(data, &cfg)
	if len(cfg.Recent) != 1 {
		t.Fatal("recent not persisted")
	}
}
func TestZIPImagesAudioRangeAndPermissions(t *testing.T) {
	s := setupMedia(t)
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	for _, name := range []string{"10.png", "2.png", "notes.txt"} {
		f, _ := z.Create(name)
		if strings.HasSuffix(name, ".png") {
			png.Encode(f, image.NewRGBA(image.Rect(0, 0, 30, 60)))
		} else {
			f.Write([]byte("text"))
		}
	}
	z.Close()
	os.WriteFile(filepath.Join(s.cfg.Roots[0].Path, "images.zip"), data.Bytes(), 0600)
	w := request(s, false, "GET", "/api/comic?root=test&path=images.zip", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"pages":2`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, endpoint := range []string{"page", "thumb"} {
		w = request(s, false, "GET", "/api/"+endpoint+"?root=test&path=images.zip&page=0", "")
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/") {
			t.Fatal(endpoint, w.Code)
		}
	}
	os.WriteFile(filepath.Join(s.cfg.Roots[0].Path, "sound.wav"), []byte("RIFF0123456789WAVE"), 0600)
	fixtureDevice(s)
	r := httptest.NewRequest("GET", "http://localhost/api/file?root=test&path=sound.wav", nil)
	r.AddCookie(&http.Cookie{Name: "media_session", Value: "user"})
	r.AddCookie(&http.Cookie{Name: "media_device", Value: "fixture-token"})
	r.Header.Set("Range", "bytes=4-7")
	w = httptest.NewRecorder()
	s.handler(false).ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "0123" || w.Header().Get("Content-Type") != "audio/wav" || w.Header().Get("Content-Disposition") != "" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	request(s, true, "PUT", "/api/roots", `{"id":"test","access":"denied"}`)
	for _, path := range []string{"/api/comic?root=test&path=images.zip", "/api/file?root=test&path=sound.wav"} {
		if w = request(s, false, "GET", path, ""); w.Code != 404 {
			t.Fatal("new media permission bypass")
		}
	}
}
