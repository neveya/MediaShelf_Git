package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

type Appearance struct {
	Colors     map[string]string `json:"colors"`
	Extensions map[string]string `json:"extensions"`
}

func defaultAppearance() Appearance {
	a := Appearance{map[string]string{"video": "#c92a2a", "comic": "#27843b", "archive": "#2462a5", "audio": "#cf6c0a", "text": "#666666", "image": "#7851a9", "other": "#000000"}, map[string]string{}}
	for category, extensions := range map[string]string{"video": "mp4 m4v webm ogv mov mkv avi wmv", "comic": "cbz", "archive": "zip rar 7z tar gz cbr bz2 xz", "audio": "mp3 m4a flac wav ogg aac opus wma", "text": "txt md csv log json xml yaml yml ini html css js", "image": "jpg jpeg png gif webp avif bmp svg"} {
		for _, ext := range strings.Fields(extensions) {
			a.Extensions[ext] = category
		}
	}
	return a
}
func (s *Server) appearance(w http.ResponseWriter, r *http.Request, admin bool) {
	if r.Method == "GET" {
		s.mu.Lock()
		a := s.cfg.Appearance
		if a.Colors == nil {
			a = defaultAppearance()
		}
		s.mu.Unlock()
		jsonOut(w, a)
		return
	}
	if !admin {
		fail(w, 403, "관리자 전용")
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v Appearance
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&v) != nil || len(v.Extensions) > 1000 {
		fail(w, 400, "설정 입력 오류 (확장자 최대 1,000개)")
		return
	}
	defaults := defaultAppearance()
	if len(v.Colors) != len(defaults.Colors) {
		fail(w, 400, "모든 분류의 색상을 지정하세요.")
		return
	}
	for key, color := range v.Colors {
		if _, ok := defaults.Colors[key]; !ok || !colorPattern.MatchString(color) {
			fail(w, 400, "색상 오류")
			return
		}
	}
	pattern := regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,39}$`)
	normalized := map[string]string{}
	for ext, category := range v.Extensions {
		ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
		if !pattern.MatchString(ext) || defaults.Colors[category] == "" {
			fail(w, 400, "확장자 또는 분류 오류")
			return
		}
		if _, ok := normalized[ext]; ok {
			fail(w, 400, "중복 확장자")
			return
		}
		normalized[ext] = category
	}
	v.Extensions = normalized
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cfg.Appearance
	s.cfg.Appearance = v
	if err := s.save(); err != nil {
		s.cfg.Appearance = old
		fail(w, 500, "설정 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
