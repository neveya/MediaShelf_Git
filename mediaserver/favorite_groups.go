package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type FavoriteGroup struct {
	Parent   string `json:"parent,omitempty"`
	MoveFrom string `json:"moveFrom,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Color    string `json:"color"`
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
		s.cfg.FavoriteGroups = append(s.cfg.FavoriteGroups, FavoriteGroup{ID: token()[:16], Name: "그룹1", Color: "#2462a5"})
	}
	return s.cfg.FavoriteGroups[0].ID
}
func (s *Server) migrateFavoritesLocked() bool {
	if s.cfg.FavoriteSchema >= 1 {
		return s.migrateGroupTreeLocked()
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
	s.migrateGroupTreeLocked()
	return true
}
func (s *Server) logFavoriteLocked(action string, f Favorite) {
	dates := map[string]time.Time{}
	for k, v := range s.cfg.FavoriteDates {
		dates[k] = v
	}
	s.cfg.FavoriteDates = dates
	if action == "delete" {
		delete(s.cfg.FavoriteDates, favoriteKey(f))
	}
	if action == "add" || action == "restore" {
		s.cfg.FavoriteDates[favoriteKey(f)] = time.Now()
	}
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
		roots := append([]Root{}, s.cfg.Roots...)
		dates := map[string]time.Time{}
		for k, v := range s.cfg.FavoriteDates {
			dates[k] = v
		}
		s.mu.Unlock()
		type item struct {
			MediaItem
			Group   string `json:"group"`
			Missing bool   `json:"missing,omitempty"`
		}
		rootByID := map[string]Root{}
		for _, root := range roots {
			rootByID[root.ID] = root
		}
		out := []item{}
		metadata := map[string]Favorite{}
		makeMissing := func(f Favorite, root Root, created time.Time) item {
			name := f.Name
			if name == "" {
				if root.FileOnly && root.FileName != "" {
					name = root.FileName
				} else if f.Path == "" || f.Path == "." {
					name = root.Name
				} else {
					name = filepath.Base(filepath.FromSlash(f.Path))
				}
			}
			k := f.Kind
			if k == "" {
				if !root.FileOnly && (f.Path == "" || f.Path == ".") {
					k = "folder"
				} else {
					k = kind(name)
				}
			}
			return item{MediaItem: MediaItem{Created: created, Name: name, Kind: k, Path: f.Path, Root: f.Root}, Group: f.Group, Missing: true}
		}
		for _, f := range favs {
			if g := r.URL.Query().Get("group"); g != "" && g != f.Group {
				continue
			}
			if !s.referenceAllowed(r, f.Root, f.Path, true) {
				continue
			}
			created := dates[favoriteKey(f)]
			p, e := s.resolve(childRequest(r, f.Root, f.Path))
			if e != nil {
				if os.IsNotExist(e) {
					if root, ok := rootByID[f.Root]; ok {
						out = append(out, makeMissing(f, root, created))
					}
				}
				continue
			}
			if !s.accessAllowed(childRequest(r, f.Root, f.Path), p, true) {
				continue
			}
			st, e := os.Stat(p)
			if e != nil {
				if os.IsNotExist(e) {
					if root, ok := rootByID[f.Root]; ok {
						out = append(out, makeMissing(f, root, created))
					}
				}
				continue
			}
			if !st.Mode().IsRegular() && !st.IsDir() {
				continue
			}
			k := kind(p)
			if st.IsDir() {
				k = "folder"
			}
			if f.Name == "" || f.Kind == "" {
				metadata[favoriteKey(f)] = Favorite{Group: f.Group, Root: f.Root, Path: f.Path, Name: st.Name(), Kind: k}
			}
			if created.IsZero() {
				created = fileCreated(st)
			}
			out = append(out, item{MediaItem: MediaItem{Created: created, Name: st.Name(), Kind: k, Path: f.Path, Root: f.Root, Size: st.Size(), Modified: st.ModTime()}, Group: f.Group})
		}
		if len(metadata) > 0 {
			s.mu.Lock()
			changed := false
			for i := range s.cfg.Favorites {
				if meta, ok := metadata[favoriteKey(s.cfg.Favorites[i])]; ok {
					if s.cfg.Favorites[i].Name == "" {
						s.cfg.Favorites[i].Name = meta.Name
						changed = true
					}
					if s.cfg.Favorites[i].Kind == "" {
						s.cfg.Favorites[i].Kind = meta.Kind
						changed = true
					}
				}
			}
			if changed {
				if e := s.save(); e != nil {
					log.Printf("즐겨찾기 메타데이터 저장 실패: %v", e)
				}
			}
			s.mu.Unlock()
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
		v.Name = st.Name()
		v.Kind = kind(p)
		if st.IsDir() {
			v.Kind = "folder"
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
	oldDates := s.cfg.FavoriteDates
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
			f.Name, f.Kind = v.Name, v.Kind
		}
		next = append(next, f)
	}
	if r.Method == "POST" && !exists {
		next = append(next, v)
		s.logFavoriteLocked("add", v)
	}
	s.cfg.Favorites = next
	if e := s.save(); e != nil {
		s.cfg.FavoriteDates = oldDates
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

	if r.Method != "DELETE" {
		seen := map[string]bool{v.ID: true}
		for id := v.Parent; id != ""; {
			if seen[id] {
				fail(w, 400, "자신 또는 하위 그룹을 상위 분류로 지정할 수 없습니다.")
				return
			}
			seen[id] = true
			parent := s.groupLocked(id)
			if parent == nil {
				fail(w, 400, "상위 그룹이 없습니다.")
				return
			}
			id = parent.Parent
		}
		if old := s.groupLocked(v.ID); r.Method == "PUT" && old != nil && old.Parent != "" && old.Parent != v.Parent && v.MoveFrom != old.Parent {
			fail(w, 409, "상위 분류 이동을 확인한 후 다시 저장하세요.")
			return
		}
	}
	v.MoveFrom = ""
	oldFolders := s.cfg.FavoriteFolders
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
			fallbackParent := ""
			if g.Parent != "" && g.Parent != v.ID && s.groupLocked(g.Parent) != nil {
				fallbackParent = g.Parent
			}
			next := []Favorite{}
			for _, f := range oldF {
				if f.Group != v.ID {
					next = append(next, f)
				}
			}
			s.cfg.Favorites = next
			groups := []FavoriteGroup{}
			for _, g := range oldG {
				if g.ID != v.ID {
					if g.Parent == v.ID {
						g.Parent = fallbackParent
					}
					groups = append(groups, g)
				}
			}
			s.cfg.FavoriteGroups = groups
			s.cfg.FavoriteFolders = moveFolderGroups(s.cfg.FavoriteFolders, "", map[string]bool{v.ID: true})
			// Group deletion is permanent, including old restore records.
			history := []FavoriteEvent{}
			for _, event := range oldH {
				if event.Favorite.Group != v.ID {
					history = append(history, event)
				}
			}
			s.cfg.FavoriteHistory = history
		}
	}
	if e := s.save(); e != nil {
		s.cfg.FavoriteGroups, s.cfg.Favorites, s.cfg.FavoriteHistory = oldG, oldF, oldH
		s.cfg.FavoriteFolders = oldFolders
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
			if p, err := s.resolve(childRequest(r, e.Favorite.Root, e.Favorite.Path)); err == nil && !s.accessAllowed(childRequest(r, e.Favorite.Root, e.Favorite.Path), p, true) {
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
	if err != nil || !s.accessAllowed(childRequest(r, f.Root, f.Path), p, true) {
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
	oldDates := s.cfg.FavoriteDates
	oldG, oldF, oldH := s.cfg.FavoriteGroups, s.cfg.Favorites, s.cfg.FavoriteHistory
	if s.groupLocked(f.Group) == nil {
		if len(s.cfg.FavoriteGroups) >= 500 {
			fail(w, 400, "그룹 수 제한")
			return
		}
		s.cfg.FavoriteGroups = append(append([]FavoriteGroup{}, oldG...), FavoriteGroup{ID: f.Group, Name: event.GroupName, Color: event.Color})
	}
	s.cfg.Favorites = append(append([]Favorite{}, oldF...), f)
	s.logFavoriteLocked("restore", f)
	if err := s.save(); err != nil {
		s.cfg.FavoriteDates = oldDates
		s.cfg.FavoriteGroups, s.cfg.Favorites, s.cfg.FavoriteHistory = oldG, oldF, oldH
		fail(w, 500, "복원 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
