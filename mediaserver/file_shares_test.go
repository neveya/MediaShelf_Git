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

func TestSingleFileShareIsolationAndIndependentPermissions(t *testing.T) {
	s := setupMedia(t)
	file := filepath.Join(s.cfg.Roots[0].Path, "private.txt")
	body, _ := json.Marshal(map[string]string{"path": file, "name": "One file"})
	if w := request(s, true, "POST", "/api/file-shares", string(body)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rt := s.cfg.Roots[len(s.cfg.Roots)-1]
	if !rt.FileOnly || !rt.IndexDisabled {
		t.Fatal("not an isolated file share")
	}
	b := loginBrowser(t, s)
	d := browserStatus(t, s, b)
	assignDevice(t, s, d.ID, "approved", map[string]string{"test": "denied", rt.ID: "visible"})
	endpoint := "/api/file?root=" + rt.ID
	if w := b.call(s, "GET", endpoint, ""); w.Code != 200 {
		t.Fatal("file grant should be independent of folder grant", w.Code, w.Body.String())
	}
	for _, suffix := range []string{"../nested/Match.mp4", "private.txt", "nested", "..", "./../private.txt"} {
		if w := b.call(s, "GET", endpoint+"&path="+suffix, ""); w.Code == 200 {
			t.Fatal("file root exposed another path", suffix)
		}
	}
	if w := b.call(s, "GET", "/api/search?root="+rt.ID+"&q=private&stream=1", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("single file search failed", w.Code, w.Body.String())
	}
	setUserPermissions(t, s, d.ID, map[string]bool{"favorites": true})
	body, _ = json.Marshal(Favorite{Root: rt.ID, Path: ""})
	if w := b.call(s, "POST", "/api/favorites", string(body)); w.Code != 200 {
		t.Fatal("favorite file share", w.Code, w.Body.String())
	}
	if w := b.call(s, "GET", "/api/favorites", ""); !strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("favorite file share missing", w.Body.String())
	}
	if w := b.call(s, "POST", "/api/recent", string(body)); w.Code != 200 {
		t.Fatal("recent file share", w.Code, w.Body.String())
	}
	if w := b.call(s, "GET", "/api/recent", ""); !strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("recent file share missing")
	}
	// File shares are exposed as files in the WebDAV root, and use the same permissions.
	creds := b.call(s, "POST", "/api/device-dav", "{}")
	var auth struct{ Username, Password string }
	json.Unmarshal(creds.Body.Bytes(), &auth)
	req := httptest.NewRequest("PROPFIND", "http://localhost:8787/dav/", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	req.SetBasicAuth(auth.Username, auth.Password)
	req.Header.Set("Depth", "1")
	res := httptest.NewRecorder()
	s.handler(false).ServeHTTP(res, req)
	if res.Code != 207 || !strings.Contains(res.Body.String(), "One file") {
		t.Fatal("DAV file share listing", res.Code, res.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8787/dav/"+rt.ID+"/", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	req.SetBasicAuth(auth.Username, auth.Password)
	res = httptest.NewRecorder()
	s.handler(false).ServeHTTP(res, req)
	if res.Code != 200 {
		t.Fatal("DAV file share download", res.Code, res.Body.String())
	}
	// A file replaced by a directory must never turn into a directory share.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0700); err != nil {
		t.Fatal(err)
	}
	if w := b.call(s, "GET", endpoint, ""); w.Code == 200 {
		t.Fatal("replacement directory exposed")
	}
	if w := request(s, true, "GET", endpoint, ""); w.Code == 200 {
		t.Fatal("admin replacement directory exposed")
	}
}
