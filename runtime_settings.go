package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func validPorts(public, admin int) bool {
	return public > 0 && public <= 65535 && admin > 0 && admin <= 65535 && public != admin
}

func (s *Server) runtimeSettings(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == "GET" {
		p, a := s.cfg.Port, s.cfg.AdminPort
		if p == 0 {
			p = s.port
		}
		if a == 0 {
			a = s.adminPort
		}
		jsonOut(w, map[string]any{"port": p, "adminPort": a, "activePort": s.port, "activeAdminPort": s.adminPort, "iconPath": s.cfg.IconPath})
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		Port      int    `json:"port"`
		AdminPort int    `json:"adminPort"`
		IconPath  string `json:"iconPath"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&v) != nil || !validPorts(v.Port, v.AdminPort) {
		fail(w, 400, "포트는 서로 다른 1~65535 값이어야 합니다.")
		return
	}
	v.IconPath = strings.TrimSpace(v.IconPath)
	if v.IconPath != "" {
		if !filepath.IsAbs(v.IconPath) || !strings.EqualFold(filepath.Ext(v.IconPath), ".ico") {
			fail(w, 400, "서버 PC의 .ico 파일 전체 경로를 입력하세요.")
			return
		}
		st, err := os.Stat(v.IconPath)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
			fail(w, 400, "2MB 이하의 아이콘 파일을 확인하세요.")
			return
		}
		if !validIcon(v.IconPath) {
			fail(w, 400, "Windows에서 읽을 수 있는 ICO 파일이 아닙니다.")
			return
		}
	}
	oldP, oldA, oldIcon := s.cfg.Port, s.cfg.AdminPort, s.cfg.IconPath
	s.cfg.Port, s.cfg.AdminPort, s.cfg.IconPath = v.Port, v.AdminPort, v.IconPath
	if err := s.save(); err != nil {
		s.cfg.Port, s.cfg.AdminPort, s.cfg.IconPath = oldP, oldA, oldIcon
		fail(w, 500, "설정 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true, "restartRequired": true})
}

// WebDAV authenticates on every request. Revoke its credentials as well, so
// clients cannot silently recreate a session immediately after this action.
func (s *Server) revokeAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := append([]RegisteredDevice(nil), s.cfg.RegisteredDevices...)
	credentials := 0
	for i := range s.cfg.RegisteredDevices {
		d := &s.cfg.RegisteredDevices[i]
		if d.DAVHash != "" {
			credentials++
		}
		d.DAVHash = ""
		d.Version++
	}
	if err := s.save(); err != nil {
		s.cfg.RegisteredDevices = old
		fail(w, 500, "설정 저장 실패")
		return
	}
	count := 0
	for id, session := range s.sessions {
		if !session.Admin {
			delete(s.sessions, id)
			count++
		}
	}
	jsonOut(w, map[string]int{"sessions": count, "davCredentials": credentials})
}
