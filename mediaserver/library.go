package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type RecentEntry struct {
	Device string    `json:"device"`
	Root   string    `json:"root"`
	Path   string    `json:"path"`
	Seen   time.Time `json:"seen"`
}

func recentOwner(r *http.Request) string {
	if a, _ := r.Context().Value(adminContextKey{}).(bool); a {
		return "local-admin"
	}
	return deviceID(r)
}
func (s *Server) recordRecent(r *http.Request, root, path string) error {
	owner := recentOwner(r)
	if owner == "" {
		return errors.New("missing device")
	}
	path = filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cfg.Recent
	for _, v := range old {
		if v.Device == owner {
			if v.Root == root && strings.EqualFold(v.Path, path) && time.Since(v.Seen) < 10*time.Second {
				return nil
			}
			break
		}
	}
	next := []RecentEntry{{owner, root, path, time.Now()}}
	count := 1
	for _, v := range old {
		if len(next) >= 1000 {
			break
		}
		if v.Device == owner {
			if v.Root == root && strings.EqualFold(v.Path, path) {
				continue
			}
			if count >= 100 {
				continue
			}
			count++
		}
		next = append(next, v)
	}
	s.cfg.Recent = next
	if e := s.save(); e != nil {
		s.cfg.Recent = old
		return e
	}
	return nil
}
func (s *Server) recent(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var v Favorite
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&v) != nil {
			fail(w, 400, "입력 오류")
			return
		}
		p, e := s.resolve(childRequest(r, v.Root, v.Path))
		if e != nil {
			fail(w, 404, "파일 없음")
			return
		}
		st, e := os.Stat(p)
		if e != nil || !st.Mode().IsRegular() {
			fail(w, 400, "일반 파일만 기록합니다.")
			return
		}
		if s.recordRecent(r, v.Root, v.Path) != nil {
			fail(w, 500, "최근 기록 저장 실패")
			return
		}
		jsonOut(w, map[string]bool{"ok": true})
		return
	}
	if r.Method != "GET" {
		fail(w, 405, "GET / POST required")
		return
	}
	s.mu.Lock()
	list := append([]RecentEntry{}, s.cfg.Recent...)
	s.mu.Unlock()
	type entry struct {
		MediaItem
		Accessed time.Time `json:"accessed"`
	}
	out := []entry{}
	for _, v := range list {
		if v.Device != recentOwner(r) {
			continue
		}
		p, e := s.resolve(childRequest(r, v.Root, v.Path))
		if e != nil || !s.accessAllowed(childRequest(r, v.Root, v.Path), p, true) {
			continue
		}
		st, e := os.Stat(p)
		if e != nil || !st.Mode().IsRegular() {
			continue
		}
		out = append(out, entry{MediaItem{fileCreated(st), st.Name(), kind(p), v.Path, v.Root, st.Size(), st.ModTime()}, v.Seen})
	}
	jsonOut(w, out)
}

type importInput struct {
	Root string
	Path string
}
type importCandidate struct {
	Favorite
	Name     string `json:"name"`
	RootName string `json:"rootName"`
}
type importRow struct {
	Input      string            `json:"input"`
	Candidates []importCandidate `json:"candidates"`
	Status     string            `json:"status"`
	More       bool              `json:"more"`
}

func parseFavoriteInput(text string) ([]importInput, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := []importInput{}
	probe := csv.NewReader(strings.NewReader(text))
	probe.FieldsPerRecord = -1
	head, headErr := probe.Read()
	csvHeader := false
	if headErr == nil {
		for _, cell := range head {
			if strings.EqualFold(strings.TrimSpace(cell), "path") {
				csvHeader = true
			}
		}
	}
	if csvHeader {
		rd := csv.NewReader(strings.NewReader(text))
		rd.FieldsPerRecord = -1
		records, e := rd.ReadAll()
		if e != nil {
			return nil, e
		}
		if len(records) == 0 {
			return out, nil
		}
		columns := map[string]int{}
		for i, v := range records[0] {
			columns[strings.TrimSpace(strings.ToLower(v))] = i
		}
		pi, ok := columns["path"]
		if !ok {
			return nil, errors.New("CSV에는 path 열이 필요합니다")
		}
		ri := -1
		for _, key := range []string{"root_id", "root", "root_name"} {
			if n, ok := columns[key]; ok {
				ri = n
				break
			}
		}
		for _, record := range records[1:] {
			if pi >= len(record) {
				return nil, errors.New("CSV 열 개수 오류")
			}
			value := record[pi]
			if ei, ok := columns["escaped"]; ok && ei < len(record) && record[ei] == "1" {
				value = strings.TrimPrefix(value, "'")
			}
			v := importInput{Path: value}
			if ri >= 0 && ri < len(record) {
				v.Root = strings.TrimSpace(record[ri])
			}
			if v.Path != "" {
				out = append(out, v)
			}
		}
	} else {
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" {
				out = append(out, importInput{Path: line})
			}
		}
	}
	if len(out) > 1000 {
		return nil, errors.New("한 번에 1,000개까지 등록할 수 있습니다")
	}
	return out, nil
}
func (s *Server) favoritePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		Text string `json:"text"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&v) != nil {
		fail(w, 400, "입력 크기 또는 형식 오류")
		return
	}
	inputs, e := parseFavoriteInput(v.Text)
	if e != nil {
		fail(w, 400, e.Error())
		return
	}
	s.mu.Lock()
	roots := append([]Root{}, s.cfg.Roots...)
	s.mu.Unlock()
	needed := map[string]bool{}
	for _, in := range inputs {
		if !strings.ContainsAny(in.Path, `/\:`) {
			needed[strings.ToLower(in.Path)] = true
		}
	}
	names := map[string][]importCandidate{}
	if len(needed) > 0 {
		for _, root := range roots {
			if root.FileOnly {
				name := strings.ToLower(filepath.Base(root.Path))
				if needed[name] {
					names[name] = append(names[name], importCandidate{Favorite{Root: root.ID, Path: "."}, filepath.Base(root.Path), root.Name})
				}
				continue
			}
			var entries []indexEntry
			if s.index != nil && !root.IndexDisabled {
				x := s.index.get(root.ID)
				if x == nil {
					fail(w, 503, "색인 준비 중입니다. 색인 완료 후 다시 미리보기 하세요.")
					return
				}
				var status indexStatus
				entries, status = x.snapshot()
				if !status.Ready {
					fail(w, 503, "첫 색인 생성 중입니다. 완료 후 다시 시도하세요.")
					return
				}
			} else {
				x := rootIndex{root: root, exclude: filepath.Join(filepath.Dir(s.configPath), "search-index")}
				found, _, err := x.collect(r.Context(), root.Path)
				if err != nil {
					fail(w, 503, "파일명 검색용 폴더 읽기 실패: "+root.Name)
					return
				}
				for _, entry := range found {
					entries = append(entries, entry)
				}
			}
			for _, entry := range entries {
				if entry.Item.Kind != "folder" && needed[entry.Lower] {
					names[entry.Lower] = append(names[entry.Lower], importCandidate{Favorite{Root: root.ID, Path: entry.Item.Path}, entry.Item.Name, root.Name})
				}
			}
		}
	}
	rows := []importRow{}
	for _, in := range inputs {
		if r.Context().Err() != nil {
			return
		}
		row := importRow{Input: in.Path, Status: "파일 없음", Candidates: []importCandidate{}}
		seen := map[string]bool{}
		add := func(root Root, rel string) {
			rel = filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
			key := root.ID + ":" + strings.ToLower(rel)
			if seen[key] {
				return
			}
			p, err := s.resolve(childRequest(r, root.ID, rel))
			if err != nil {
				return
			}
			st, err := os.Stat(p)
			if err != nil || !st.Mode().IsRegular() {
				return
			}
			seen[key] = true
			if len(row.Candidates) >= 20 {
				row.More = true
				return
			}
			row.Candidates = append(row.Candidates, importCandidate{Favorite{Root: root.ID, Path: rel}, st.Name(), root.Name})
		}
		for _, root := range roots {
			if in.Root != "" && in.Root != root.ID && !strings.EqualFold(in.Root, root.Name) {
				continue
			}
			if filepath.IsAbs(in.Path) {
				if rel, err := filepath.Rel(root.Path, in.Path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					add(root, rel)
				}
			} else if strings.ContainsAny(in.Path, `/\`) {
				add(root, in.Path)
			} else {
				for _, candidate := range names[strings.ToLower(in.Path)] {
					if candidate.Root == root.ID {
						add(root, candidate.Path)
					}
				}
			}
		}
		if len(row.Candidates) == 1 && !row.More {
			row.Status = "등록 가능"
		} else if len(row.Candidates) > 1 || row.More {
			row.Status = "동일 파일명 여러 개 · 선택 필요"
		}
		rows = append(rows, row)
	}
	jsonOut(w, rows)
}
func (s *Server) favoriteBulk(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		Group  string     `json:"group,omitempty"`
		Groups []string   `json:"groups,omitempty"`
		Items  []Favorite `json:"items"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&v) != nil || len(v.Items) > 1000 || len(v.Groups) > 500 {
		fail(w, 400, "최대 1,000개까지 등록하세요.")
		return
	}
	for i, item := range v.Items {
		v.Items[i].Path = filepath.ToSlash(filepath.Clean(filepath.FromSlash(item.Path)))
		if !s.referenceAllowed(r, item.Root, v.Items[i].Path, false) {
			fail(w, 403, "파일 접근 권한이 없거나 공유가 해제되었습니다: "+item.Path)
			return
		}
		p, e := s.resolve(childRequest(r, item.Root, v.Items[i].Path))
		if e != nil {
			fail(w, 400, "공유 폴더에 없는 파일: "+item.Path)
			return
		}
		st, e := os.Stat(p)
		if e != nil || (!st.Mode().IsRegular() && !st.IsDir()) {
			fail(w, 400, "파일이나 폴더가 아닙니다: "+item.Path)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateFavoritesLocked()
	groups := append([]string{}, v.Groups...)
	if v.Group != "" {
		groups = append(groups, v.Group)
	}
	if len(groups) == 0 && len(v.Items) > 0 {
		groups = append(groups, s.defaultGroupLocked())
	}
	if len(groups) == 0 {
		fail(w, 400, "즐겨찾기 그룹을 선택하세요.")
		return
	}
	groupSeen := map[string]bool{}
	orderedGroups := make([]string, 0, len(groups))
	for _, group := range groups {
		if s.groupLocked(group) == nil {
			fail(w, 400, "즐겨찾기 그룹이 없습니다.")
			return
		}
		if groupSeen[group] {
			continue
		}
		groupSeen[group] = true
		orderedGroups = append(orderedGroups, group)
	}
	oldDates := s.cfg.FavoriteDates
	old, oldLog := s.cfg.Favorites, s.cfg.FavoriteHistory
	next := append([]Favorite{}, old...)
	seen := map[string]bool{}
	for _, f := range old {
		seen[favoriteKey(f)] = true
	}
	added := 0
	for _, item := range v.Items {
		for _, group := range orderedGroups {
			f := item
			f.Group = group
			if !seen[favoriteKey(f)] {
				seen[favoriteKey(f)] = true
				next = append(next, f)
				s.logFavoriteLocked("add", f)
				added++
			}
		}
	}
	s.cfg.Favorites = next
	if err := s.save(); err != nil {
		s.cfg.FavoriteDates = oldDates
		s.cfg.Favorites, s.cfg.FavoriteHistory = old, oldLog
		fail(w, 500, "즐겨찾기 저장 실패")
		return
	}
	jsonOut(w, map[string]int{"added": added, "total": len(next)})
}
func csvSafe(value string) string {
	if strings.HasPrefix(value, "'") || strings.HasPrefix(value, "=") || strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "@") || strings.HasPrefix(value, "\t") || strings.HasPrefix(value, "\r") {
		return "'" + value
	}
	return value
}
func (s *Server) favoriteExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		fail(w, 405, "GET required")
		return
	}
	s.mu.Lock()
	favs := append([]Favorite{}, s.cfg.Favorites...)
	roots := append([]Root{}, s.cfg.Roots...)
	groups := append([]FavoriteGroup{}, s.cfg.FavoriteGroups...)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="MediaShelf-favorites.csv"`)
	io.WriteString(w, "\ufeff")
	cw := csv.NewWriter(w)
	cw.Write([]string{"root_id", "root_name", "path", "escaped", "group_id", "group_name"})
	for _, f := range favs {
		if group := r.URL.Query().Get("group"); group != "" && f.Group != group {
			continue
		}
		p, err := s.resolve(childRequest(r, f.Root, f.Path))
		if err != nil || !s.accessAllowed(childRequest(r, f.Root, f.Path), p, true) {
			continue
		}
		name := ""
		for _, root := range roots {
			if root.ID == f.Root {
				name = root.Name
			}
		}
		groupName := ""
		for _, g := range groups {
			if g.ID == f.Group {
				groupName = g.Name
			}
		}
		cw.Write([]string{f.Root, csvSafe(name), csvSafe(f.Path), "1", f.Group, csvSafe(groupName)})
	}
	cw.Flush()
}
