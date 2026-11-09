package main

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"
)

func passwordHash(password string) (string, error) {
	salt := []byte(token())
	key, e := pbkdf2.Key(sha256.New, password, salt, 210000, 32)
	if e != nil {
		return "", e
	}
	return "pbkdf2-sha256$210000$" + hex.EncodeToString(salt) + "$" + hex.EncodeToString(key), nil
}
func verifyPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) == 1 {
		return subtle.ConstantTimeCompare([]byte(hash(password)), []byte(stored)) == 1
	}
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" || parts[1] != "210000" {
		return false
	}
	salt, e := hex.DecodeString(parts[2])
	if e != nil {
		return false
	}
	key, e := pbkdf2.Key(sha256.New, password, salt, 210000, 32)
	return e == nil && subtle.ConstantTimeCompare([]byte(hex.EncodeToString(key)), []byte(parts[3])) == 1
}
func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		PageSize int `json:"pageSize"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&v) != nil || v.PageSize < 10 || v.PageSize > 50 || v.PageSize%10 != 0 {
		fail(w, 400, "표시 개수는 10, 20, 30, 40, 50 중 선택하세요.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cfg.PageSize
	s.cfg.PageSize = v.PageSize
	if e := s.save(); e != nil {
		s.cfg.PageSize = old
		fail(w, 500, "설정 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		Current string `json:"current"`
		New     string `json:"new"`
		Confirm string `json:"confirm"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v) != nil {
		fail(w, 400, "입력 오류")
		return
	}
	if utf8.RuneCountInString(v.New) < 8 || utf8.RuneCountInString(v.New) > 128 || v.New != v.Confirm || strings.TrimSpace(v.New) != v.New {
		fail(w, 400, "새 비밀번호는 앞뒤 공백 없이 8~128자로 입력하고 확인 값도 일치해야 합니다.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !verifyPassword(v.Current, s.cfg.PasswordHash) {
		fail(w, 400, "현재 비밀번호가 맞지 않습니다.")
		return
	}
	next, e := passwordHash(v.New)
	if e != nil {
		fail(w, 500, "비밀번호 처리 실패")
		return
	}
	old := s.cfg.PasswordHash
	s.cfg.PasswordHash = next
	if e = s.save(); e != nil {
		s.cfg.PasswordHash = old
		fail(w, 500, "저장 실패")
		return
	}
	s.sessions = map[string]*Session{}
	s.attempts = map[string]Attempt{}
	jsonOut(w, map[string]bool{"ok": true})
}
