package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFavoriteFolderLifecycleAndExclusiveMembership(t *testing.T) {
	s := setupMedia(t)
	s.cfg.FavoriteGroups = []FavoriteGroup{{ID: "g1", Name: "one", Color: "#2462a5"}, {ID: "g2", Name: "two", Color: "#2462a5"}}
	s.cfg.FavoriteSchema = 2
	s.cfg.Favorites = []Favorite{{Root: "test", Path: "private.txt", Group: "g1"}}
	create := func(body string) FavoriteFolder {
		t.Helper()
		w := request(s, true, "POST", "/api/favorite-folders", body)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var f FavoriteFolder
		json.Unmarshal(w.Body.Bytes(), &f)
		return f
	}
	if w := request(s, false, "POST", "/api/favorite-folders", `{"name":"no"}`); w.Code != 403 {
		t.Fatal("public folder mutation")
	}
	a := create(`{"name":"A","color":"#ff8800","groups":["g1","g1","g2"]}`)
	if len(a.Groups) != 2 {
		t.Fatal("dedup")
	}
	beforeMove, _ := json.Marshal(s.cfg.FavoriteFolders)
	if w := request(s, true, "POST", "/api/favorite-folders", `{"name":"B","groups":["g1"]}`); w.Code != 409 {
		t.Fatal("move accepted without confirmation")
	}
	afterMove, _ := json.Marshal(s.cfg.FavoriteFolders)
	if string(beforeMove) != string(afterMove) {
		t.Fatal("unconfirmed move mutated folders")
	}
	if w := request(s, true, "POST", "/api/favorite-folders", `{"name":"B","groups":["g1"],"moveFrom":{"g1":"stale"}}`); w.Code != 409 {
		t.Fatal("stale confirmation accepted")
	}
	b := create(`{"name":"B","groups":["g1"],"moveFrom":{"g1":"` + a.ID + `"}}`)
	if !reflect.DeepEqual(s.cfg.FavoriteFolders[0].Groups, []string{"g2"}) {
		t.Fatal("group in two folders")
	}
	if w := request(s, true, "PUT", "/api/favorite-folders", `{"id":"`+b.ID+`","name":"renamed","color":"#112233","groups":["g1","g2"],"moveFrom":{"g2":"`+a.ID+`"}}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if len(s.cfg.FavoriteFolders[0].Groups) != 0 {
		t.Fatal("move did not remove old membership")
	}
	if w := request(s, true, "PUT", "/api/favorite-folders", `{"id":"`+b.ID+`","name":"bad","groups":["absent"]}`); w.Code != 400 {
		t.Fatal("invalid group")
	}
	if w := request(s, true, "POST", "/api/favorite-folders", `{"name":"","color":"red"}`); w.Code != 400 {
		t.Fatal("validation")
	}
	before, _ := json.Marshal(s.cfg.FavoriteFolders)
	config := s.configPath
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	if w := request(s, true, "PUT", "/api/favorite-folders", `{"id":"`+a.ID+`","name":"failed","groups":["g1"],"moveFrom":{"g1":"`+b.ID+`"}}`); w.Code != 500 {
		t.Fatal("save failure")
	}
	after, _ := json.Marshal(s.cfg.FavoriteFolders)
	if string(before) != string(after) {
		t.Fatal("rollback changed membership")
	}
	s.configPath = config
	if w := request(s, true, "DELETE", "/api/favorite-folders", `{"id":"`+b.ID+`"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if len(s.cfg.Favorites) != 1 || len(s.cfg.FavoriteGroups) != 2 {
		t.Fatal("folder delete removed favorites")
	}
	data, e := os.ReadFile(config)
	if e != nil {
		t.Fatal(e)
	}
	var loaded Config
	json.Unmarshal(data, &loaded)
	if len(loaded.FavoriteFolders) != 1 || loaded.FavoriteFolders[0].ID != a.ID {
		t.Fatal("folder persistence")
	}
	create(`{"name":"C","groups":["g1"]}`)
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	before, _ = json.Marshal(s.cfg.FavoriteFolders)
	if w := request(s, true, "DELETE", "/api/favorite-groups", `{"id":"g1"}`); w.Code != 500 {
		t.Fatal("group rollback")
	}
	after, _ = json.Marshal(s.cfg.FavoriteFolders)
	if string(before) != string(after) {
		t.Fatal("group rollback lost folder membership")
	}
	s.configPath = config
	if w := request(s, true, "DELETE", "/api/favorite-groups", `{"id":"g1"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for _, f := range s.cfg.FavoriteFolders {
		for _, id := range f.Groups {
			if id == "g1" {
				t.Fatal("stale group reference")
			}
		}
	}
}

func TestUnfiledMoveRequiresCurrentSourceConfirmation(t *testing.T) {
	s := setupMedia(t)
	s.cfg.FavoriteGroups = []FavoriteGroup{{ID: "g", Name: "group", Color: "#2462a5"}}
	s.cfg.FavoriteFolders = []FavoriteFolder{{ID: "f", Name: "folder", Color: "#2462a5", Groups: []string{"g"}}}
	for _, body := range []string{`{"id":"f","name":"folder","groups":[]}`, `{"id":"f","name":"folder","groups":[],"moveFrom":{"g":"old"}}`} {
		if w := request(s, true, "PUT", "/api/favorite-folders", body); w.Code != 409 {
			t.Fatal("unconfirmed removal accepted", w.Code)
		}
		if len(s.cfg.FavoriteFolders[0].Groups) != 1 {
			t.Fatal("unconfirmed removal changed folder")
		}
	}
	if w := request(s, true, "PUT", "/api/favorite-folders", `{"id":"f","name":"folder","groups":[],"moveFrom":{"g":"f"}}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if len(s.cfg.FavoriteFolders[0].Groups) != 0 || len(s.cfg.FavoriteGroups) != 1 {
		t.Fatal("confirmed unfiled move failed")
	}
}
