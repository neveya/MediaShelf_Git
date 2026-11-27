package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestFolderZIPPermissionsAndContents(t *testing.T) {
	s := setupMedia(t)
	base := s.cfg.Roots[0].Path
	os.Mkdir(filepath.Join(base, "empty"), 0700)
	os.Mkdir(filepath.Join(base, "hidden"), 0700)
	os.WriteFile(filepath.Join(base, "hidden", "secret.txt"), []byte("hidden"), 0600)
	s.cfg.Roots = append(s.cfg.Roots, Root{ID: "deny", Path: filepath.Join(base, "nested"), Access: "denied"}, Root{ID: "hide", Path: filepath.Join(base, "hidden"), Access: "hidden"})
	for _, admin := range []bool{false, true} {
		w := request(s, admin, "GET", "/api/folder-download?root=test&path=", "")
		if w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" {
			t.Fatal(w.Code, w.Body.String())
		}
		z, e := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
		if e != nil {
			t.Fatal(e)
		}
		names := map[string]string{}
		for _, f := range z.File {
			r, e := f.Open()
			if e != nil {
				t.Fatal(e)
			}
			b, e := io.ReadAll(r)
			r.Close()
			if e != nil {
				t.Fatal(e)
			}
			names[f.Name] = string(b)
		}
		if names["private.txt"] != "secret" {
			t.Fatal(names)
		}
		if _, ok := names["empty/"]; !ok {
			t.Fatal("empty folder lost")
		}
		_, nested := names["nested/Match.mp4"]
		_, hidden := names["hidden/secret.txt"]
		if nested != admin || hidden != admin {
			t.Fatal("nested policy bypass", names)
		}
	}
	for _, path := range []string{"../", "nested", "match.cbz"} {
		if w := request(s, false, "GET", "/api/folder-download?root=test&path="+path, ""); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	s.cfg.Paused = true
	if w := request(s, false, "GET", "/api/folder-download?root=test", ""); w.Code != 503 {
		t.Fatal("pause bypass")
	}
	s.cfg.Paused = false
	if w := request(s, true, "POST", "/api/folder-download?root=test", ""); w.Code != 405 {
		t.Fatal("method")
	}
}

func TestGroupPermanentDeletion(t *testing.T) {
	s := setupMedia(t)
	s.migrateFavoritesLocked()
	w := request(s, true, "POST", "/api/favorite-groups", `{"name":"remove"}`)
	var group FavoriteGroup
	json.Unmarshal(w.Body.Bytes(), &group)
	body := `{"group":"` + group.ID + `","root":"test","path":"private.txt"}`
	request(s, true, "POST", "/api/favorites", body)
	request(s, true, "DELETE", "/api/favorites", body)
	event := s.cfg.FavoriteHistory[0].ID
	request(s, true, "POST", "/api/favorites", body)
	if w = request(s, false, "DELETE", "/api/favorite-groups", `{"id":"`+group.ID+`"}`); w.Code != 403 {
		t.Fatal("public delete")
	}
	if w = request(s, true, "DELETE", "/api/favorite-groups", `{"id":"`+group.ID+`"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for _, e := range s.cfg.FavoriteHistory {
		if e.Favorite.Group == group.ID {
			t.Fatal("restore history retained")
		}
	}
	for _, f := range s.cfg.Favorites {
		if f.Group == group.ID {
			t.Fatal("favorite retained")
		}
	}
	if w = request(s, true, "POST", "/api/favorite-history", `{"id":"`+event+`"}`); w.Code != 404 {
		t.Fatal("permanent group restored")
	}
	if _, e := os.Stat(filepath.Join(s.cfg.Roots[0].Path, "private.txt")); e != nil {
		t.Fatal("original deleted")
	}
}

func TestFolderPickerAuthorizationAndCancellation(t *testing.T) {
	s := testServer(t)
	original := chooseFolder
	defer func() { chooseFolder = original }()
	calls := 0
	chooseFolder = func() (string, error) { calls++; return `C:\Media`, nil }
	if w := request(s, false, "POST", "/api/pick-folder", `{}`); w.Code != 403 {
		t.Fatal("public picker")
	}
	if w := request(s, true, "GET", "/api/pick-folder", ""); w.Code != 405 {
		t.Fatal("GET picker")
	}
	if calls != 0 {
		t.Fatal("opened without authorization")
	}
	w := request(s, true, "POST", "/api/pick-folder", `{}`)
	var result struct {
		Path      string
		Cancelled bool
	}
	json.Unmarshal(w.Body.Bytes(), &result)
	if w.Code != 200 || result.Path != `C:\Media` || result.Cancelled {
		t.Fatal(w.Body.String())
	}
	chooseFolder = func() (string, error) { return "", nil }
	w = request(s, true, "POST", "/api/pick-folder", `{}`)
	json.Unmarshal(w.Body.Bytes(), &result)
	if !result.Cancelled || len(s.cfg.Roots) != 0 {
		t.Fatal("cancel changed roots")
	}
	folderPickerLock.Lock()
	w = request(s, true, "POST", "/api/pick-folder", `{}`)
	folderPickerLock.Unlock()
	if w.Code != 409 {
		t.Fatal("multiple picker windows")
	}
}

func TestFolderZIPDeviceGrantAndLinkBoundary(t *testing.T) {
	s := setupMedia(t)
	base := s.cfg.Roots[0].Path
	s.cfg.Roots = append(s.cfg.Roots, Root{ID: "nested", Path: filepath.Join(base, "nested")})
	browser := loginBrowser(t, s)
	id := browserStatus(t, s, browser).ID
	assignDevice(t, s, id, "approved", map[string]string{"test": "visible", "nested": "denied"})
	w := browser.call(s, "GET", "/api/folder-download?root=test", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	z, e := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range z.File {
		if f.Name == "nested/Match.mp4" {
			t.Fatal("device grant bypass")
		}
	}
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0600)
	if err := os.Symlink(outside, filepath.Join(base, "link")); err != nil {
		t.Log("symlink creation unavailable:", err)
		return
	}
	w = request(s, true, "GET", "/api/folder-download?root=test", "")
	z, e = zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range z.File {
		if f.Name == "link/secret.txt" {
			t.Fatal("external link included")
		}
	}
}
