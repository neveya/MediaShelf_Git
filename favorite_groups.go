package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type FavoriteGroup struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}
type FavoriteEvent struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Action    string    `json:"action"`
	Favorite  Favorite  `json:"favorite"`
	GroupName string    `json:"groupName"`
	Color     string    `json:"color"`
}

var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func favoriteKey(f Favorite) string { return f.Group + "\n" + f.Root + "\n" + strings.ToLower(f.Path) }
func (s *Server) groupLocked(id string) *FavoriteGroup {
	for i := range s.cfg.FavoriteGroups {
		if s.cfg.FavoriteGroups[i].ID == id {
			return &s.cfg.FavoriteGroups[i]
		}
	}
	return nil
}
func (s *Server) defaultGroupLocked() string {
	if len(s.cfg.FavoriteGroups) == 0 {
		s.cfg.FavoriteGroups = append(s.cfg.FavoriteGroups, FavoriteGroup{token()[:16], "그룹1", "#2462a5"})
	}
	return s.cfg.FavoriteGroups[0].ID
}
func (s *Server) migrateFavoritesLocked() bool {
	if s.cfg.FavoriteSchema >= 1 {
		return false
	}
	s.cfg.FavoriteSchema = 1
	if len(s.cfg.Favorites) > 0 {
		id := s.defaultGroupLocked()
		for i := range s.cfg.Favorites {
			if s.cfg.Favorites[i].Group == "" {
				s.cfg.Favorites[i].Group = id
			}
		}
	}
	return true
}
func (s *Server) logFavoriteLocked(action string, f Favorite) {
	g := s.groupLocked(f.Group)
	name, color := "삭제된 그룹", "#2462a5"
	if g != nil {
		name, color = g.Name, g.Color
	}
	e := FavoriteEvent{token()[:16], time.Now(), action, f, name, color}
	next := []FavoriteEvent{e}
	for _, old := range s.cfg.FavoriteHistory {
		if len(next) >= 1000 {
			break
		}
		if time.Since(old.At) <= 30*24*time.Hour {
			next = append(next, old)
		}
	}
	s.cfg.FavoriteHistory = next
}
func (s *Server) favorites(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		s.mu.Lock()
		s.migrateFavoritesLocked()
		favs := append([]Favorite{}, s.cfg.Favorites...)
		s.mu.Unlock()
		type item struct {
			MediaItem
			Group string `json:"group"`
		}
		out := []item{}
		for _, f := range favs {
			if g := r.URL.Query().Get("group"); g != "" && g != f.Group {
				continue
			}
			if !s.referenceAllowed(r, f.Root, f.Path, true) {
				continue
			}
			p, e := s.resolve(childRequest(r, f.Root, f.Path))
			if e != nil || !s.accessAllowed(r, p, true) {
				continue
			}
			st, e := os.Stat(p)
			if e != nil || (!st.Mode().IsRegular() && !st.IsDir()) {
				continue
			}
			k := kind(p)
			if st.IsDir() {
				k = "folder"
			}
			out = append(out, item{MediaItem{st.Name(), k, f.Path, f.Root, st.Size(), st.ModTime()}, f.Group})
		}
		jsonOut(w, out)
		return
	}
	if r.Method != "POST" && r.Method != "DELETE" {
		fail(w, 405, "POST / DELETE required")
		return
	}
	var v Favorite
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&v) != nil {
		fail(w, 400, "입력 오류")
		return
	}
	v.Path = filepath.ToSlash(filepath.Clean(filepath.FromSlash(v.Path)))
	if !s.referenceAllowed(r, v.Root, v.Path, false) {
		fail(w, 403, "폴더 접근 권한 없음")
		return
	}
	// Deletion may target a missing file, but still enforce all root policies.
	if r.Method == "POST" {
		p, e := s.resolve(childRequest(r, v.Root, v.Path))
		if e != nil {
			fail(w, 404, "파일이나 폴더 없음")
			return
		}
		st, e := os.Stat(p)
		if e != nil || (!st.Mode().IsRegular() && !st.IsDir()) {
			fail(w, 400, "파일이나 폴더를 선택하세요.")
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.migrateFavoritesLocked()
	oldGroups := append([]FavoriteGroup{}, s.cfg.FavoriteGroups...)
	if v.Group == "" {
		v.Group = s.defaultGroupLocked()
	}
	if s.groupLocked(v.Group) == nil {
		fail(w, 400, "즐겨찾기 그룹이 없습니다.")
		return
	}
	old, oldLog := s.cfg.Favorites, s.cfg.FavoriteHistory
	next := []Favorite{}
	exists := false
	for _, f := range old {
		if favoriteKey(f) == favoriteKey(v) {
			exists = true
			if r.Method == "DELETE" {
				s.logFavoriteLocked("delete", f)
				continue
			}
		}
		next = append(next, f)
	}
	if r.Method == "POST" && !exists {
		next = append(next, v)
		s.logFavoriteLocked("add", v)
	}
	s.cfg.Favorites = next
	if e := s.save(); e != nil {
		s.cfg.Favorites, s.cfg.FavoriteHistory, s.cfg.FavoriteGroups = old, oldLog, oldGroups
		fail(w, 500, "즐겨찾기 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
func (s *Server) favoriteGroups(w http.ResponseWriter, r *http.Request, admin bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.migrateFavoritesLocked()
	if r.Method == "GET" {
		jsonOut(w, append([]FavoriteGroup{}, s.cfg.FavoriteGroups...))
		return
	}
	if !admin {
		fail(w, 403, "그룹 관리는 관리자 전용입니다.")
		return
	}
	if r.Method != "POST" && r.Method != "PUT" && r.Method != "DELETE" {
		fail(w, 405, "POST / PUT / DELETE required")
		return
	}
	var v FavoriteGroup
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v) != nil {
		fail(w, 400, "입력 오류")
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if v.Color == "" {
		v.Color = "#2462a5"
	}
	if r.Method != "DELETE" && (v.Name == "" || len([]rune(v.Name)) > 80 || !colorPattern.MatchString(v.Color)) {
		fail(w, 400, "그룹 이름(1~80자)과 색상을 확인하세요.")
		return
	}
	oldG, oldF, oldH := append([]FavoriteGroup{}, s.cfg.FavoriteGroups...), s.cfg.Favorites, s.cfg.FavoriteHistory
	if r.Method == "POST" {
		if len(oldG) >= 500 {
			fail(w, 400, "그룹은 최대 500개입니다.")
			return
		}
		v.ID = token()[:16]
		s.cfg.FavoriteGroups = append(s.cfg.FavoriteGroups, v)
	} else {
		g := s.groupLocked(v.ID)
		if g == nil {
			fail(w, 404, "그룹 없음")
			return
		}
		if r.Method == "PUT" {
			*g = v
		} else {
			next := []Favorite{}
			for _, f := range oldF {
				if f.Group == v.ID {
					s.logFavoriteLocked("delete", f)
				} else {
					next = append(next, f)
				}
			}
			s.cfg.Favorites = next
			groups := []FavoriteGroup{}
			for _, g := range oldG {
				if g.ID != v.ID {
					groups = append(groups, g)
				}
			}
			s.cfg.FavoriteGroups = groups
		}
	}
	if e := s.save(); e != nil {
		s.cfg.FavoriteGroups, s.cfg.Favorites, s.cfg.FavoriteHistory = oldG, oldF, oldH
		fail(w, 500, "그룹 저장 실패")
		return
	}
	jsonOut(w, v)
}
func (s *Server) favoriteHistory(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	history := append([]FavoriteEvent{}, s.cfg.FavoriteHistory...)
	s.mu.Unlock()
	if r.Method == "GET" {
		out := []FavoriteEvent{}
		for _, e := range history {
			if time.Since(e.At) > 30*24*time.Hour || !s.referenceAllowed(r, e.Favorite.Root, e.Favorite.Path, true) {
				continue
			}
			if p, err := s.resolve(childRequest(r, e.Favorite.Root, e.Favorite.Path)); err == nil && !s.accessAllowed(r, p, true) {
				continue
			}
			out = append(out, e)
		}
		jsonOut(w, out)
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "GET / POST required")
		return
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&v) != nil {
		fail(w, 400, "입력 오류")
		return
	}
	var event *FavoriteEvent
	for i := range history {
		if history[i].ID == v.ID && history[i].Action == "delete" && time.Since(history[i].At) <= 30*24*time.Hour {
			event = &history[i]
			break
		}
	}
	if event == nil {
		fail(w, 404, "복원 가능한 기록이 없습니다.")
		return
	}
	f := event.Favorite
	p, err := s.resolve(childRequest(r, f.Root, f.Path))
	if err != nil || !s.accessAllowed(r, p, true) {
		fail(w, 404, "원본이 없거나 접근 권한이 없습니다.")
		return
	}
	st, err := os.Stat(p)
	if err != nil || (!st.IsDir() && !st.Mode().IsRegular()) {
		fail(w, 404, "원본을 찾을 수 없습니다.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Recheck history after taking the mutation lock.
	present := false
	for _, e := range s.cfg.FavoriteHistory {
		if e.ID == v.ID {
			present = true
		}
	}
	if !present {
		fail(w, 409, "기록이 갱신되었습니다.")
		return
	}
	for _, existing := range s.cfg.Favorites {
		if favoriteKey(existing) == favoriteKey(f) {
			jsonOut(w, map[string]bool{"ok": true, "alreadyPresent": true})
			return
		}
	}
	oldG, oldF, oldH := s.cfg.FavoriteGroups, s.cfg.Favorites, s.cfg.FavoriteHistory
	if s.groupLocked(f.Group) == nil {
		if len(s.cfg.FavoriteGroups) >= 500 {
			fail(w, 400, "그룹 수 제한")
			return
		}
		s.cfg.FavoriteGroups = append(append([]FavoriteGroup{}, oldG...), FavoriteGroup{f.Group, event.GroupName, event.Color})
	}
	s.cfg.Favorites = append(append([]Favorite{}, oldF...), f)
	s.logFavoriteLocked("restore", f)
	if err := s.save(); err != nil {
		s.cfg.FavoriteGroups, s.cfg.Favorites, s.cfg.FavoriteHistory = oldG, oldF, oldH
		fail(w, 500, "복원 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
