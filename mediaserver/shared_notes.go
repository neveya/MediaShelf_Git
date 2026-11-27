package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

type SharedNote struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Content     string `json:"content"`
	Author      string `json:"author"`
	Created     int64  `json:"created"`
	Modified    int64  `json:"modified"`
	Pinned      int64  `json:"pinned"`
	Shared      bool   `json:"shared"`
	OwnerDevice string `json:"ownerDevice,omitempty"`
}

type DeletedSharedNote struct {
	Note      SharedNote `json:"note"`
	DeletedAt int64      `json:"deletedAt"`
}

const noteTrashRetention = 7 * 24 * time.Hour

func noteOwnerID(r *http.Request) string {
	if localAdmin(r) {
		return "admin"
	}
	return deviceID(r)
}

func normalizeLegacyNote(n SharedNote) SharedNote {
	// Existing notes predate per-note visibility and were visible to everyone.
	if n.OwnerDevice == "" {
		n.OwnerDevice = "admin"
		n.Shared = true
	}
	return n
}

func noteVisibleTo(n SharedNote, r *http.Request) bool {
	n = normalizeLegacyNote(n)
	return localAdmin(r) || n.Shared || n.OwnerDevice == noteOwnerID(r)
}

func notesVisibleTo(notes []SharedNote, r *http.Request) []SharedNote {
	visible := make([]SharedNote, 0, len(notes))
	for _, note := range notes {
		note = normalizeLegacyNote(note)
		if noteVisibleTo(note, r) {
			visible = append(visible, note)
		}
	}
	return visible
}

type sharedNoteView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	Author   string `json:"author"`
	Created  int64  `json:"created"`
	Modified int64  `json:"modified"`
	Pinned   int64  `json:"pinned"`
	Shared   bool   `json:"shared"`
	CanShare bool   `json:"canShare"`
}

type sharedNoteTrashView struct {
	sharedNoteView
	DeletedAt int64 `json:"deletedAt"`
}

func noteViews(notes []SharedNote, r *http.Request) []sharedNoteView {
	visible := notesVisibleTo(notes, r)
	views := make([]sharedNoteView, 0, len(visible))
	for _, note := range visible {
		views = append(views, sharedNoteView{ID: note.ID, Name: note.Name, Content: note.Content, Author: note.Author, Created: note.Created, Modified: note.Modified, Pinned: note.Pinned, Shared: note.Shared, CanShare: localAdmin(r) || note.OwnerDevice == noteOwnerID(r)})
	}
	return views
}

func noteTrashViews(trash []DeletedSharedNote, r *http.Request) []sharedNoteTrashView {
	views := make([]sharedNoteTrashView, 0, len(trash))
	for _, deleted := range trash {
		note := normalizeLegacyNote(deleted.Note)
		if !noteVisibleTo(note, r) {
			continue
		}
		views = append(views, sharedNoteTrashView{
			sharedNoteView: sharedNoteView{ID: note.ID, Name: note.Name, Content: note.Content, Author: note.Author, Created: note.Created, Modified: note.Modified, Pinned: note.Pinned, Shared: note.Shared, CanShare: localAdmin(r) || note.OwnerDevice == noteOwnerID(r)},
			DeletedAt:      deleted.DeletedAt,
		})
	}
	return views
}

func (s *Server) pruneNoteTrashLocked(now time.Time) error {
	cutoff := now.Add(-noteTrashRetention).UnixMilli()
	kept := make([]DeletedSharedNote, 0, len(s.cfg.NoteTrash))
	changed := false
	for _, deleted := range s.cfg.NoteTrash {
		if deleted.DeletedAt <= 0 || deleted.DeletedAt <= cutoff {
			changed = true
			continue
		}
		kept = append(kept, deleted)
	}
	if !changed {
		return nil
	}
	oldTrash, oldRevision := s.cfg.NoteTrash, s.cfg.NotesRevision
	s.cfg.NoteTrash = kept
	s.cfg.NotesRevision++
	if err := s.save(); err != nil {
		s.cfg.NoteTrash, s.cfg.NotesRevision = oldTrash, oldRevision
		return err
	}
	return nil
}

func (s *Server) runNoteTrashMaintenance() {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		s.mu.Lock()
		err := s.pruneNoteTrashLocked(time.Now())
		s.mu.Unlock()
		if err != nil {
			log.Printf("메모 휴지통 정리 실패: %v", err)
		}
	}
}

func (s *Server) exportSharedNotes(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		fail(w, 405, "GET required")
		return
	}
	s.mu.Lock()
	notes := notesVisibleTo(s.cfg.SharedNotes, r)
	s.mu.Unlock()
	if id := r.URL.Query().Get("id"); id != "" {
		found := false
		for _, note := range notes {
			if note.ID == id {
				notes = []SharedNote{note}
				found = true
				break
			}
		}
		if !found {
			fail(w, 404, "메모를 찾을 수 없습니다.")
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="MediaShelf-note.txt"`)
	} else {
		w.Header().Set("Content-Disposition", `attachment; filename="MediaShelf-notes.txt"`)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	for i, note := range notes {
		if i > 0 {
			_, _ = w.Write([]byte("\n---\n\n"))
		}
		_, _ = fmt.Fprintf(w, "%s\n작성자: %s\n생성: %s\n수정: %s\n\n%s\n", note.Name, note.Author, time.UnixMilli(note.Created).Format(time.RFC3339), time.UnixMilli(note.Modified).Format(time.RFC3339), note.Content)
	}
}

func (s *Server) sharedNotes(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "PUT" {
		fail(w, 405, "GET / PUT required")
		return
	}
	if r.Method != "GET" && !can(r, "editNotes") {
		fail(w, 403, "공유 메모 편집 권한이 필요합니다.")
		return
	}
	var input struct {
		Revision int64        `json:"revision"`
		Notes    []SharedNote `json:"notes"`
	}
	if r.Method == "PUT" {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 10<<20)).Decode(&input) != nil || len(input.Notes) > 1000 {
			fail(w, 400, "메모 형식 또는 크기 제한 오류")
			return
		}
		seen := map[string]bool{}
		total := 0
		for i := range input.Notes {
			n := &input.Notes[i]
			n.Name = strings.TrimSpace(n.Name)
			total += len(n.Content)
			if n.ID == "" || len(n.ID) > 80 || seen[n.ID] || n.Name == "" || len([]rune(n.Name)) > 120 || len(n.Content) > 1<<20 || total > 8<<20 {
				fail(w, 400, "이름은 1~120자, 메모는 각각 1MB·전체 8MB까지 지원합니다.")
				return
			}
			seen[n.ID] = true
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == "GET" {
		if err := s.pruneNoteTrashLocked(time.Now()); err != nil {
			fail(w, 500, "메모 휴지통 정리 실패")
			return
		}
		trash := []sharedNoteTrashView{}
		if can(r, "editNotes") {
			trash = noteTrashViews(s.cfg.NoteTrash, r)
		}
		jsonOut(w, map[string]any{"revision": s.cfg.NotesRevision, "notes": noteViews(s.cfg.SharedNotes, r), "trash": trash, "canEdit": can(r, "editNotes")})
		return
	}
	if input.Revision != s.cfg.NotesRevision {
		fail(w, 409, "다른 관리 화면에서 메모가 변경되었습니다. 내용을 복사하고 새로고침하세요.")
		return
	}

	old, oldTrash, rev := s.cfg.SharedNotes, s.cfg.NoteTrash, s.cfg.NotesRevision
	trashIDs := make(map[string]bool, len(oldTrash))
	for _, deleted := range oldTrash {
		trashIDs[deleted.Note.ID] = true
	}
	for _, note := range input.Notes {
		if trashIDs[note.ID] {
			fail(w, 409, "이 메모는 휴지통에 있습니다. 먼저 복원하세요.")
			return
		}
	}
	owner := noteOwnerID(r)
	incoming := make(map[string]SharedNote, len(input.Notes))
	for _, n := range input.Notes {
		incoming[n.ID] = n
	}
	next := make([]SharedNote, 0, len(old)+len(input.Notes))
	nextTrash := append([]DeletedSharedNote{}, oldTrash...)
	stamp := time.Now().UnixMilli()
	oldIDs := make(map[string]bool, len(old))
	for _, raw := range old {
		prev := normalizeLegacyNote(raw)
		oldIDs[prev.ID] = true
		if prev.Pinned >= stamp {
			stamp = prev.Pinned + 1
		}
		editable := localAdmin(r) || noteVisibleTo(prev, r)
		if !editable {
			next = append(next, prev)
			continue
		}
		n, exists := incoming[prev.ID]
		if !exists {
			// Omitted visible notes move to the seven-day trash. Private notes owned by
			// other devices are never in the caller's view and remain untouched.
			if !trashIDs[prev.ID] {
				nextTrash = append(nextTrash, DeletedSharedNote{Note: prev, DeletedAt: time.Now().UnixMilli()})
				trashIDs[prev.ID] = true
			}
			continue
		}
		n.OwnerDevice = prev.OwnerDevice
		n.Author = prev.Author
		n.Created = prev.Created
		n.Shared = prev.Shared
		if localAdmin(r) || prev.OwnerDevice == owner {
			n.Shared = incoming[prev.ID].Shared
		}
		n.Pinned = prev.Pinned
		if incoming[prev.ID].Pinned == 0 {
			n.Pinned = 0
		} else if incoming[prev.ID].Pinned != prev.Pinned {
			n.Pinned = stamp
			stamp++
		}
		n.Modified = prev.Modified
		if n.Name != prev.Name || n.Content != prev.Content || n.Shared != prev.Shared {
			n.Modified = time.Now().UnixMilli()
		}
		next = append(next, n)
	}
	for _, n := range input.Notes {
		if oldIDs[n.ID] {
			continue
		}
		// A new memo always starts private; sharing is a separate, confirmed action.
		n.OwnerDevice = owner
		n.Shared = false
		n.Author = "관리자"
		if !localAdmin(r) {
			if device := s.deviceLocked(owner); device != nil {
				n.Author = device.Alias
				if n.Author == "" {
					n.Author = device.Name
				}
			}
		}
		n.Created = time.Now().UnixMilli()
		n.Modified = n.Created
		n.Pinned = 0
		next = append(next, n)
	}
	if len(nextTrash) > 1000 {
		fail(w, 400, "휴지통은 최대 1,000개까지 보관할 수 있습니다. 휴지통에서 오래된 메모를 영구 삭제한 뒤 다시 시도하세요.")
		return
	}
	totalContent := 0
	for _, note := range next {
		totalContent += len(note.Content)
	}
	if len(next) > 1000 || totalContent > 8<<20 {
		fail(w, 400, "메모는 전체 1,000개, 전체 내용 8MB까지 지원합니다.")
		return
	}
	s.cfg.SharedNotes = next
	s.cfg.NoteTrash = nextTrash
	s.cfg.NotesRevision++
	if err := s.save(); err != nil {
		s.cfg.SharedNotes, s.cfg.NoteTrash = old, oldTrash
		s.cfg.NotesRevision = rev
		fail(w, 500, "메모 저장 실패")
		return
	}
	trash := []sharedNoteTrashView{}
	if can(r, "editNotes") {
		trash = noteTrashViews(s.cfg.NoteTrash, r)
	}
	jsonOut(w, map[string]any{"revision": s.cfg.NotesRevision, "notes": noteViews(s.cfg.SharedNotes, r), "trash": trash, "canEdit": can(r, "editNotes")})
}

func (s *Server) sharedNotesTrash(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	if !can(r, "editNotes") {
		fail(w, 403, "공유 메모 편집 권한이 필요합니다.")
		return
	}
	var input struct {
		Action string `json:"action"`
		ID     string `json:"id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || input.ID == "" || len(input.ID) > 80 || (input.Action != "restore" && input.Action != "purge") {
		fail(w, 400, "휴지통 작업 정보가 올바르지 않습니다.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.pruneNoteTrashLocked(time.Now()); err != nil {
		fail(w, 500, "메모 휴지통 정리 실패")
		return
	}
	index := -1
	for i, deleted := range s.cfg.NoteTrash {
		if deleted.Note.ID == input.ID && noteVisibleTo(deleted.Note, r) {
			index = i
			break
		}
	}
	if index < 0 {
		fail(w, 404, "휴지통에서 메모를 찾을 수 없습니다.")
		return
	}
	oldNotes, oldTrash, oldRevision := s.cfg.SharedNotes, s.cfg.NoteTrash, s.cfg.NotesRevision
	deleted := s.cfg.NoteTrash[index]
	if input.Action == "restore" {
		for _, note := range s.cfg.SharedNotes {
			if note.ID == deleted.Note.ID {
				fail(w, 409, "같은 메모가 이미 있습니다.")
				return
			}
		}
		if len(s.cfg.SharedNotes) >= 1000 {
			fail(w, 400, "메모는 전체 1,000개까지 지원합니다.")
			return
		}
		totalContent := len(deleted.Note.Content)
		for _, note := range s.cfg.SharedNotes {
			totalContent += len(note.Content)
		}
		if totalContent > 8<<20 {
			fail(w, 400, "메모는 전체 내용 8MB까지 지원합니다.")
			return
		}
		s.cfg.SharedNotes = append(append([]SharedNote{}, s.cfg.SharedNotes...), normalizeLegacyNote(deleted.Note))
	}
	s.cfg.NoteTrash = append(append([]DeletedSharedNote{}, s.cfg.NoteTrash[:index]...), s.cfg.NoteTrash[index+1:]...)
	s.cfg.NotesRevision++
	if err := s.save(); err != nil {
		s.cfg.SharedNotes, s.cfg.NoteTrash, s.cfg.NotesRevision = oldNotes, oldTrash, oldRevision
		fail(w, 500, "휴지통 변경 저장 실패")
		return
	}
	jsonOut(w, map[string]any{"revision": s.cfg.NotesRevision, "notes": noteViews(s.cfg.SharedNotes, r), "trash": noteTrashViews(s.cfg.NoteTrash, r), "action": input.Action})
}
