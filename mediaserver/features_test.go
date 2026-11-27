package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupMedia(t *testing.T) *Server {
	s := testServer(t)
	dir := t.TempDir()
	s.cfg.Roots = []Root{{ID: "test", Name: "내 서재", Path: dir}}
	os.Mkdir(filepath.Join(dir, "nested"), 0700)
	os.WriteFile(filepath.Join(dir, "nested", "Match.mp4"), []byte("0123456789"), 0600)
	os.WriteFile(filepath.Join(dir, "match.cbz"), []byte("invalid"), 0600)
	os.WriteFile(filepath.Join(dir, "private.txt"), []byte("secret"), 0600)
	return s
}
func TestSearchAndSharedFavorites(t *testing.T) {
	s := setupMedia(t)
	w := request(s, false, "GET", "/api/search?root=test&q=MATCH", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "nested/Match.mp4") || !strings.Contains(w.Body.String(), "match.cbz") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(s, false, "GET", "/api/search?root=test&q=match&recursive=0", "")
	if strings.Contains(w.Body.String(), "Match.mp4") {
		t.Fatal("nonrecursive search leaked child")
	}
	w = request(s, true, "POST", "/api/favorites", `{"root":"test","path":"nested/Match.mp4"}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = request(s, false, "GET", "/api/favorites", "")
	if !strings.Contains(w.Body.String(), "Match.mp4") {
		t.Fatal("favorites not shared")
	}
	data, e := os.ReadFile(s.configPath)
	if e != nil {
		t.Fatal(e)
	}
	var cfg Config
	if json.Unmarshal(data, &cfg) != nil || len(cfg.Favorites) != 1 {
		t.Fatal("favorites not persisted")
	}
	w = request(s, false, "DELETE", "/api/favorites", `{"root":"test","path":"nested/Match.mp4"}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = request(s, false, "GET", "/api/favorites", "")
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal("remove failed")
	}
}
func TestThumbnails(t *testing.T) {
	s := setupMedia(t)
	im := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 640; x++ {
			im.Set(x, y, color.RGBA{90, 150, 200, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, im)
	os.WriteFile(filepath.Join(s.cfg.Roots[0].Path, "image.png"), b.Bytes(), 0600)
	var cb bytes.Buffer
	z := zip.NewWriter(&cb)
	f, _ := z.Create("1.png")
	f.Write(b.Bytes())
	z.Close()
	os.WriteFile(filepath.Join(s.cfg.Roots[0].Path, "cover.cbz"), cb.Bytes(), 0600)
	for _, p := range []string{"image.png", "cover.cbz"} {
		w := request(s, false, "GET", "/api/thumb?root=test&path="+p, "")
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatal(p, w.Code, w.Body.String())
		}
		cfg, _, e := image.DecodeConfig(w.Body)
		if e != nil || cfg.Width != 320 || cfg.Height != 240 {
			t.Fatal("invalid thumbnail", cfg, e)
		}
	}
}
func davRequest(s *Server, method, path, depth, password string) *httptest.ResponseRecorder {
	fixtureDevice(s)
	r := httptest.NewRequest(method, "http://localhost:8787"+path, nil)
	if password != "" {
		r.SetBasicAuth("device-fixture", password)
	}
	if depth != "" {
		r.Header.Set("Depth", depth)
	}
	w := httptest.NewRecorder()
	s.handler(false).ServeHTTP(w, r)
	return w
}
func TestReadOnlyWebDAV(t *testing.T) {
	s := setupMedia(t)
	w := davRequest(s, "PROPFIND", "/dav/", "1", "")
	if w.Code != 401 {
		t.Fatal("auth bypass")
	}
	w = davRequest(s, "PROPFIND", "/dav/", "1", "test-password")
	if w.Code != 207 {
		t.Fatal(w.Code, w.Body.String())
	}
	var m davMulti
	if e := xml.Unmarshal(w.Body.Bytes(), &m); e != nil || len(m.Responses) != 2 || m.Responses[1].Propstat.Prop.Name != "내 서재" {
		t.Fatal("bad XML", e, w.Body.String())
	}
	w = davRequest(s, "PROPFIND", "/dav/test/", "1", "test-password")
	if w.Code != 207 || !strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("file visibility", w.Body.String())
	}
	w = davRequest(s, "GET", "/dav/test/nested/Match.mp4", "", "test-password")
	if w.Code != 200 || w.Body.String() != "0123456789" {
		t.Fatal("get failed")
	}
	for _, method := range []string{"DELETE", "PUT", "MOVE", "MKCOL"} {
		if w = davRequest(s, method, "/dav/test/nested/Match.mp4", "", "test-password"); w.Code != 405 {
			t.Fatal("DAV write allowed", method, w.Code)
		}
	}
	w = davRequest(s, "GET", "/dav/test/"+url.PathEscape("..")+"/private.txt", "", "test-password")
	if w.Code != 403 {
		t.Fatal("traversal not blocked")
	}
	r := httptest.NewRequest("GET", "http://localhost/dav/test/nested/Match.mp4", nil)
	r.SetBasicAuth("device-fixture", "test-password")
	r.Header.Set("Range", "bytes=2-5")
	w = httptest.NewRecorder()
	s.handler(false).ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || w.Body.String() != "2345" {
		t.Fatal("DAV range", w.Code)
	}
	w = davRequest(s, "OPTIONS", "/dav/", "", "test-password")
	if w.Code != 204 {
		t.Fatal("OPTIONS failed")
	}
}

func TestSettingsAndPasswordChange(t *testing.T) {
	s := setupMedia(t)
	w := request(s, false, "POST", "/api/settings", `{"pageSize":10}`)
	if w.Code != 403 {
		t.Fatal("remote settings mutation")
	}
	w = request(s, true, "POST", "/api/settings", `{"pageSize":15}`)
	if w.Code != 400 {
		t.Fatal("invalid page size allowed")
	}
	w = request(s, true, "POST", "/api/settings", `{"pageSize":60}`)
	if w.Code != 400 {
		t.Fatal("maximum not enforced")
	}
	w = request(s, true, "POST", "/api/settings", `{"pageSize":10}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = request(s, false, "GET", "/api/info", "")
	if !strings.Contains(w.Body.String(), `"pageSize":10`) {
		t.Fatal("setting not shared")
	}
	w = request(s, true, "POST", "/api/password", `{"current":"wrong","new":"easy phrase 2026","confirm":"easy phrase 2026"}`)
	if w.Code != 400 {
		t.Fatal("old password not checked")
	}
	w = request(s, true, "POST", "/api/password", `{"current":"test-password","new":"easy phrase 2026","confirm":"easy phrase 2026"}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if len(s.sessions) != 0 || !strings.HasPrefix(s.cfg.PasswordHash, "pbkdf2-sha256$") {
		t.Fatal("sessions or hash")
	}
	w = request(s, false, "GET", "/api/info", "")
	if w.Code != 401 {
		t.Fatal("old session survived")
	}
	w = request(s, false, "POST", "/api/login", `{"password":"test-password"}`)
	if w.Code != 401 {
		t.Fatal("old password survived")
	}
	w = request(s, false, "POST", "/api/login", `{"password":"easy phrase 2026"}`)
	if w.Code != 200 {
		t.Fatal("new password rejected", w.Body.String())
	}
	w = davRequest(s, "PROPFIND", "/dav/", "1", "easy phrase 2026")
	if w.Code != 401 {
		t.Fatal("shared password accepted as device credential")
	}
	w = davRequest(s, "PROPFIND", "/dav/", "1", "test-password")
	if w.Code != 207 {
		t.Fatal("device credential unexpectedly changed")
	}
	data, _ := os.ReadFile(s.configPath)
	var cfg Config
	json.Unmarshal(data, &cfg)
	if cfg.PageSize != 10 || !verifyPassword("easy phrase 2026", cfg.PasswordHash) {
		t.Fatal("new settings did not persist")
	}
}

func TestAllFilesAndSafeDownload(t *testing.T) {
	s := setupMedia(t)
	dir := s.cfg.Roots[0].Path
	for name, data := range map[string]string{"demo.html": "<script>alert('not rendered')</script>", "README": "no extension", "sample.pdf": "pdf sample"} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	w := request(s, false, "GET", "/api/list?root=test", "")
	for _, name := range []string{"demo.html", "README", "sample.pdf", "private.txt"} {
		if !strings.Contains(w.Body.String(), name) {
			t.Fatal("file omitted", name, w.Body.String())
		}
	}
	w = request(s, false, "GET", "/api/file?root=test&path=demo.html", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal("active content not forced to download", w.Code, w.Header())
	}
	w = request(s, false, "GET", "/api/file?root=test&path=README", "")
	if w.Code != 200 || w.Body.String() != "no extension" {
		t.Fatal("extensionless download")
	}
	w = request(s, false, "POST", "/api/favorites", `{"root":"test","path":"sample.pdf"}`)
	if w.Code != 200 {
		t.Fatal("document favorite")
	}
	w = request(s, false, "GET", "/api/search?root=test&q=sample&ext=pdf&type=document", "")
	if !strings.Contains(w.Body.String(), "sample.pdf") {
		t.Fatal("document search")
	}
	w = request(s, false, "GET", "/api/search?root=test&q=sample&ext=zip", "")
	if strings.Contains(w.Body.String(), "sample.pdf") {
		t.Fatal("search extension filter")
	}
	w = davRequest(s, "GET", "/dav/test/demo.html", "", "test-password")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatal("DAV html protection")
	}
	w = davRequest(s, "GET", "/dav/test/README", "", "test-password")
	if w.Code != 200 {
		t.Fatal("DAV extensionless")
	}
	w = request(s, false, "GET", "/api/file?root=test&path=../outside.html", "")
	if w.Code != 404 {
		t.Fatal("boundary bypass")
	}
}

func TestStreamingSearchBeyondOldResultLimit(t *testing.T) {
	s := setupMedia(t)
	dir := s.cfg.Roots[0].Path
	for i := 0; i < 620; i++ {
		if e := os.WriteFile(filepath.Join(dir, fmt.Sprintf("stream-%04d.txt", i)), []byte("x"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	w := request(s, false, "GET", "/api/search?root=test&q=stream-&stream=1", "")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	dec := json.NewDecoder(w.Body)
	total, done := 0, false
	for {
		var batch struct {
			Items   []MediaItem `json:"items"`
			Done    bool        `json:"done"`
			Matched int         `json:"matched"`
		}
		e := dec.Decode(&batch)
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		total += len(batch.Items)
		done = batch.Done
		if done && batch.Matched != 620 {
			t.Fatal("incorrect count")
		}
	}
	if !done || total != 620 {
		t.Fatal("stream truncated", total, done)
	}
}

func TestLargeSearchPast50000(t *testing.T) {
	if os.Getenv("MEDIA_LARGE_TEST") != "1" {
		t.Skip("set MEDIA_LARGE_TEST=1 for 50,010-file integration test")
	}
	s := setupMedia(t)
	dir := s.cfg.Roots[0].Path
	for i := 0; i < 50010; i++ {
		if e := os.WriteFile(filepath.Join(dir, fmt.Sprintf("large-%05d.txt", i)), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(dir, "zz-final-target.txt"), []byte("target"), 0600); e != nil {
		t.Fatal(e)
	}
	w := request(s, false, "GET", "/api/search?root=test&q=zz-final-target&stream=1", "")
	dec := json.NewDecoder(w.Body)
	found, visited, done := 0, 0, false
	for {
		var batch struct {
			Items   []MediaItem `json:"items"`
			Visited int         `json:"visited"`
			Done    bool        `json:"done"`
		}
		e := dec.Decode(&batch)
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		found += len(batch.Items)
		visited = batch.Visited
		done = batch.Done
	}
	if found != 1 || visited <= 50000 || !done {
		t.Fatal(found, visited, done)
	}
	t.Logf("scanned %d entries and found final target", visited)
}
