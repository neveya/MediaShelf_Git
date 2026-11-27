package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode"
)

type FavoriteFolder struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Color  string   `json:"color"`
	Groups []string `json:"groups"`
}

// Copy before editing so a failed save can restore all membership assignments.
// Each group belongs to at most one folder. Moving it removes the old membership.
func moveFolderGroups(folders []FavoriteFolder, target string, moving map[string]bool) []FavoriteFolder {
	out := make([]FavoriteFolder, 0, len(folders))
	for _, f := range folders {
		groups := []string{}
		for _, id := range f.Groups {
			if !moving[id] || f.ID == target {
				groups = append(groups, id)
			}
		}
		f.Groups = groups
		out = append(out, f)
	}
	return out
}
func (s *Server) favoriteFolders(w http.ResponseWriter, r *http.Request, admin bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == "GET" {
		jsonOut(w, append([]FavoriteFolder{}, s.cfg.FavoriteFolders...))
		return
	}
	if !admin {
		fail(w, 403, "폴더 관리는 관리자 전용입니다.")
		return
	}
	if r.Method != "POST" && r.Method != "PUT" && r.Method != "DELETE" {
		fail(w, 405, "POST / PUT / DELETE required")
		return
	}
	var input struct {
		FavoriteFolder
		MoveFrom map[string]string `json:"moveFrom"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&input) != nil {
		fail(w, 400, "입력 오류")
		return
	}
	v := input.FavoriteFolder
	v.Name = strings.TrimSpace(v.Name)
	if v.Color == "" {
		v.Color = "#2462a5"
	}
	if r.Method != "DELETE" && (v.Name == "" || len([]rune(v.Name)) > 80 || strings.IndexFunc(v.Name, unicode.IsControl) >= 0 || !colorPattern.MatchString(v.Color)) {
		fail(w, 400, "폴더 이름(1~80자)과 색상을 확인하세요.")
		return
	}
	old := s.cfg.FavoriteFolders
	if r.Method == "POST" {
		if len(old) >= 500 {
			fail(w, 400, "폴더는 최대 500개입니다.")
			return
		}
		v.ID = token()[:16]
	} else {
		found := false
		for _, f := range old {
			if f.ID == v.ID {
				found = true
			}
		}
		if !found {
			fail(w, 404, "폴더 없음")
			return
		}
	}
	moving := map[string]bool{}
	groups := []string{}
	if r.Method != "DELETE" {
		for _, id := range v.Groups {
			if s.groupLocked(id) == nil {
				fail(w, 400, "존재하지 않는 그룹입니다. 목록을 새로고침하세요.")
				return
			}
			if !moving[id] {
				moving[id] = true
				groups = append(groups, id)
			}
		}
	}

	// Require acknowledgement of the current source, including removal to unfiled.
	if r.Method != "DELETE" {
		for _, folder := range old {
			for _, id := range folder.Groups {
				changing := (moving[id] && folder.ID != v.ID) || (folder.ID == v.ID && !moving[id])
				if changing && input.MoveFrom[id] != folder.ID {
					fail(w, 409, "그룹의 기존 폴더가 변경되었거나 이동 확인이 필요합니다. 다시 저장하여 확인하세요.")
					return
				}
			}
		}
	}
	v.Groups = groups
	next := moveFolderGroups(old, v.ID, moving)
	result := []FavoriteFolder{}
	for _, f := range next {
		if f.ID != v.ID {
			result = append(result, f)
		}
	}
	if r.Method != "DELETE" {
		result = append(result, v)
	}
	s.cfg.FavoriteFolders = result
	if err := s.save(); err != nil {
		s.cfg.FavoriteFolders = old
		fail(w, 500, "폴더 저장 실패")
		return
	}
	jsonOut(w, v)
}
