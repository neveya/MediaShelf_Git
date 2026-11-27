package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSharedNotesAuthorizationPersistenceAndConflict(t *testing.T) {
	s := setupMedia(t)
	body := func(rev int64, notes []SharedNote) string {
		v, _ := json.Marshal(map[string]any{"revision": rev, "notes": notes})
		return string(v)
	}
	b := loginBrowser(t, s)
	d := browserStatus(t, s, b)
	if w := b.call(s, "GET", "/api/notes", ""); w.Code != 403 {
		t.Fatal("pending device read")
	}
	assignDevice(t, s, d.ID, "approved", map[string]string{})
	note := SharedNote{ID: "one", Name: "Shared", Content: "hello", Author: "spoof"}
	if w := b.call(s, "PUT", "/api/notes", body(0, []SharedNote{note})); w.Code != 403 {
		t.Fatal("public mutation")
	}
	setUserPermissions(t, s, d.ID, map[string]bool{"favorites": true, "approveDevices": true})
	if w := b.call(s, "PUT", "/api/notes", body(0, []SharedNote{note})); w.Code != 403 {
		t.Fatal("delegated mutation")
	}
	if w := request(s, true, "PUT", "/api/notes", body(0, []SharedNote{note})); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if s.cfg.SharedNotes[0].Author != "관리자" {
		t.Fatal("author spoofing")
	}
	if w := b.call(s, "GET", "/api/notes", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"notes":[]`) {
		t.Fatal("new notes must remain private until explicitly shared", w.Code, w.Body.String())
	}
	note.Shared = true
	if w := request(s, true, "PUT", "/api/notes", body(1, []SharedNote{note})); w.Code != 200 {
		t.Fatal("admin share", w.Code, w.Body.String())
	}
	if w := b.call(s, "GET", "/api/notes", ""); w.Code != 200 {
		t.Fatal("approved read")
	}
	var response struct {
		Notes    []SharedNote
		CanEdit  bool
		Revision int
	}
	json.Unmarshal(b.call(s, "GET", "/api/notes", "").Body.Bytes(), &response)
	if response.CanEdit || len(response.Notes) != 1 || response.Revision != 2 {
		t.Fatal("reader response", response)
	}
	note.Content = "changed"
	note.Author = "forged"
	if w := request(s, true, "PUT", "/api/notes", body(1, []SharedNote{note})); w.Code != 409 {
		t.Fatal("stale write")
	}
	if s.cfg.SharedNotes[0].Content != "hello" {
		t.Fatal("conflict mutated data")
	}
	if w := request(s, true, "PUT", "/api/notes", body(2, []SharedNote{note})); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	raw, _ := os.ReadFile(s.configPath)
	var config Config
	json.Unmarshal(raw, &config)
	if config.NotesRevision != 3 || config.SharedNotes[0].Content != "changed" || config.SharedNotes[0].Author != "관리자" {
		t.Fatal("persistence")
	}
	oldPath := s.configPath
	s.configPath = filepath.Join(t.TempDir(), "missing", "config.json")
	if w := request(s, true, "PUT", "/api/notes", body(3, []SharedNote{})); w.Code != 500 {
		t.Fatal("save failure")
	}
	if len(s.cfg.SharedNotes) != 1 || s.cfg.NotesRevision != 3 {
		t.Fatal("failed delete rollback")
	}
	s.configPath = oldPath
	if w := request(s, true, "PUT", "/api/notes", body(3, []SharedNote{})); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if len(s.cfg.SharedNotes) != 0 || len(s.cfg.NoteTrash) != 1 || s.cfg.NoteTrash[0].Note.ID != "one" {
		t.Fatal("delete did not move the note to trash", s.cfg.SharedNotes, s.cfg.NoteTrash)
	}
	var trashResponse struct {
		Trash []sharedNoteTrashView `json:"trash"`
	}
	if w := request(s, true, "GET", "/api/notes", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &trashResponse) != nil || len(trashResponse.Trash) != 1 || trashResponse.Trash[0].DeletedAt == 0 {
		t.Fatal("admin trash listing", w.Code, w.Body.String())
	}
	if w := b.call(s, "GET", "/api/notes", ""); w.Code != 200 || strings.Contains(w.Body.String(), `"trash":[{`) {
		t.Fatal("read-only device must not see the trash", w.Code, w.Body.String())
	}
	if w := request(s, true, "POST", "/api/notes/trash", `{"action":"restore","id":"one"}`); w.Code != 200 || len(s.cfg.SharedNotes) != 1 || len(s.cfg.NoteTrash) != 0 {
		t.Fatal("restore failed", w.Code, w.Body.String())
	}
	if w := request(s, true, "PUT", "/api/notes", body(s.cfg.NotesRevision, nil)); w.Code != 200 || len(s.cfg.NoteTrash) != 1 {
		t.Fatal("second soft delete failed", w.Code, w.Body.String())
	}
	s.cfg.NoteTrash[0].DeletedAt = time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	if w := request(s, true, "GET", "/api/notes", ""); w.Code != 200 || len(s.cfg.NoteTrash) != 0 {
		t.Fatal("expired note did not leave the trash", w.Code, w.Body.String())
	}
}
