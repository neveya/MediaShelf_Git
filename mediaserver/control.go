package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Server) isPaused() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.cfg.Paused }

type pauseWriter struct {
	http.ResponseWriter
	server *Server
}

func (w *pauseWriter) Write(p []byte) (int, error) {
	if w.server.isPaused() {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}
func (w *pauseWriter) Flush() {
	if !w.server.isPaused() {
		if f, ok := w.ResponseWriter.(http.Flusher); ok {
			f.Flush()
		}
	}
}
func (w *pauseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func mediaEndpoint(p string) bool {
	switch p {
	case "/api/custom-thumbnail", "/api/favorite-folders", "/api/folder-download", "/api/favorite-groups", "/api/favorite-history", "/api/recent", "/api/favorites/export", "/api/file", "/api/list", "/api/search", "/api/favorites", "/api/comic", "/api/page", "/api/thumb":
		return true
	}
	return false
}
func (s *Server) controlSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		Enabled  bool   `json:"enabled"`
		Password string `json:"password"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v) != nil {
		fail(w, 400, "입력 오류")
		return
	}
	next := ""
	if v.Password != "" {
		if utf8.RuneCountInString(v.Password) < 8 || utf8.RuneCountInString(v.Password) > 128 || strings.TrimSpace(v.Password) != v.Password {
			fail(w, 400, "제어 비밀번호는 앞뒤 공백 없이 8~128자로 입력하세요.")
			return
		}
		var err error
		next, err = passwordHash(v.Password)
		if err != nil {
			fail(w, 500, "비밀번호 처리 실패")
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cfg
	if next != "" {
		s.cfg.ControlHash = next
	}
	if v.Enabled && s.cfg.ControlHash == "" {
		s.cfg = old
		fail(w, 400, "외부 제어용 비밀번호를 먼저 지정하세요.")
		return
	}
	s.cfg.RemoteControl = v.Enabled
	if err := s.save(); err != nil {
		s.cfg = old
		fail(w, 500, "설정 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
func (s *Server) control(w http.ResponseWriter, r *http.Request, admin bool) {
	if r.Method == "GET" {
		s.mu.Lock()
		v := map[string]bool{"enabled": s.cfg.RemoteControl, "paused": s.cfg.Paused, "hasPassword": admin && s.cfg.ControlHash != ""}
		s.mu.Unlock()
		jsonOut(w, v)
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		Paused   bool   `json:"paused"`
		Password string `json:"password"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v) != nil {
		fail(w, 400, "입력 오류")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !admin {
		if !s.cfg.RemoteControl {
			fail(w, 403, "외부 제어가 꺼져 있습니다.")
			return
		}
		key := "control:" + ipOf(r)
		a := s.attempts[key]
		if time.Since(a.Since) > time.Minute {
			a = Attempt{Since: time.Now()}
		}
		if a.Count >= 10 {
			fail(w, 429, "잠시 후 다시 시도하세요.")
			return
		}
		if !verifyPassword(v.Password, s.cfg.ControlHash) {
			a.Count++
			s.attempts[key] = a
			fail(w, 403, "제어 비밀번호가 맞지 않습니다.")
			return
		}
		delete(s.attempts, key)
	}
	old := s.cfg.Paused
	s.cfg.Paused = v.Paused
	if err := s.save(); err != nil {
		s.cfg.Paused = old
		fail(w, 500, "상태 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"paused": s.cfg.Paused})
}
