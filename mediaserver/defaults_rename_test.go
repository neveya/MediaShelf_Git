package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestNewDistributionDefaultsAndSavedPolicy(t *testing.T) {
	cfg, err := decodeConfig(nil, true)
	if err != nil || !cfg.LANOnly {
		t.Fatal("new installation must be LAN only")
	}
	for _, tc := range []struct {
		data string
		lan  bool
	}{{`{}`, false}, {`{"lanOnly":false}`, false}, {`{"lanOnly":true}`, true}} {
		cfg, err = decodeConfig([]byte(tc.data), false)
		if err != nil || cfg.LANOnly != tc.lan {
			t.Fatal("existing preference lost", tc.data)
		}
	}
	cfg.LANOnly = false
	b, _ := json.Marshal(cfg)
	var values map[string]any
	json.Unmarshal(b, &values)
	if value, exists := values["lanOnly"]; !exists || value != false {
		t.Fatal("explicit external setting omitted")
	}
	if _, err = decodeConfig([]byte(`broken`), false); err == nil {
		t.Fatal("corrupt config silently reset")
	}
}
func TestRenameSharedRootPreservesIdentity(t *testing.T) {
	s := setupMedia(t)
	s.cfg.Roots[0].Access = "hidden"
	s.cfg.Roots[0].IndexDisabled = true
	old := s.cfg.Roots[0]
	s.cfg.Favorites = []Favorite{{Root: old.ID, Path: "match.cbz"}}
	if w := request(s, false, "PATCH", "/api/roots", `{"id":"test","name":"unauthorized"}`); w.Code != 403 {
		t.Fatal("public rename allowed")
	}
	if w := request(s, true, "PATCH", "/api/roots", `{"id":"test","name":"  새 공유 이름  ","path":"C:/other","access":"visible","indexDisabled":false}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	now := s.cfg.Roots[0]
	if now.Name != "새 공유 이름" || now.Path != old.Path || now.ID != old.ID || now.Access != old.Access || now.IndexDisabled != old.IndexDisabled {
		t.Fatal("rename changed unrelated settings", now)
	}
	if _, err := os.Stat(filepath.Join(old.Path, "match.cbz")); err != nil {
		t.Fatal("original moved")
	}
	if s.cfg.Favorites[0].Root != old.ID {
		t.Fatal("favorite identity")
	}
	b, _ := os.ReadFile(s.configPath)
	var cfg Config
	json.Unmarshal(b, &cfg)
	if cfg.Roots[0].Name != now.Name {
		t.Fatal("rename not persisted")
	}
	for _, body := range []string{`{"id":"test","name":"  "}`, `{"id":"test","name":"a\nb"}`} {
		if w := request(s, true, "PATCH", "/api/roots", body); w.Code != 400 {
			t.Fatal("invalid name allowed")
		}
	}
	if w := request(s, true, "PATCH", "/api/roots", `{"id":"missing","name":"new"}`); w.Code != 404 {
		t.Fatal("missing id")
	}
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	if w := request(s, true, "PATCH", "/api/roots", `{"id":"test","name":"failed"}`); w.Code != 500 || s.cfg.Roots[0].Name != now.Name {
		t.Fatal("rollback failed")
	}
}
