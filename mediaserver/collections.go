package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Legacy categories become ordinary groups; each old membership becomes a parent link.
func (s *Server) migrateGroupTreeLocked() bool {
	if s.cfg.FavoriteSchema >= 2 {
		return false
	}
	for _, folder := range s.cfg.FavoriteFolders {
		id := "category-" + folder.ID
		for s.groupLocked(id) != nil {
			id = "category-" + id
		}
		s.cfg.FavoriteGroups = append(s.cfg.FavoriteGroups, FavoriteGroup{ID: id, Name: folder.Name, Color: folder.Color})
		for _, child := range folder.Groups {
			if g := s.groupLocked(child); g != nil {
				g.Parent = id
			}
		}
	}
	s.cfg.FavoriteFolders = nil
	s.cfg.FavoriteSchema = 2
	return true
}

func (s *Server) customThumbnailPath(root, path string) string {
	sum := sha256.Sum256([]byte(root + "\n" + strings.ToLower(filepath.ToSlash(filepath.Clean(path)))))
	return filepath.Join(filepath.Dir(s.configPath), "favorite-thumbnails", fmt.Sprintf("%x.jpg", sum))
}

func (s *Server) customThumbnailOriginalPath(root, path string) string {
	return s.customThumbnailPath(root, path) + ".original"
}

func (s *Server) customThumbnail(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" && r.Method != "POST" && r.Method != "DELETE" {
		fail(w, 405, "GET / HEAD / POST / DELETE required")
		return
	}
	root, path := r.URL.Query().Get("root"), r.URL.Query().Get("path")
	p, err := s.resolve(r)
	if err != nil || !s.referenceAllowed(r, root, path, true) {
		fail(w, 404, "파일 없음")
		return
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		fail(w, 400, "파일을 선택하세요.")
		return
	}
	s.mu.Lock()
	favorite := false
	for _, f := range s.cfg.Favorites {
		if f.Root == root && strings.EqualFold(filepath.Clean(f.Path), filepath.Clean(path)) {
			favorite = true
			break
		}
	}
	s.mu.Unlock()
	if !favorite {
		fail(w, 404, "즐겨찾기에 등록된 파일이 아닙니다.")
		return
	}
	dest := s.customThumbnailPath(root, path)
	if r.Method == "GET" || r.Method == "HEAD" {
		w.Header().Set("Cache-Control", "no-cache")
		servePath := dest
		if r.URL.Query().Get("original") == "1" {
			if _, err := os.Stat(s.customThumbnailOriginalPath(root, path)); err == nil {
				servePath = s.customThumbnailOriginalPath(root, path)
			}
		}
		http.ServeFile(w, r, servePath)
		return
	}
	if !can(r, "favorites") {
		fail(w, 403, "즐겨찾기 관리 권한이 필요합니다.")
		return
	}
	if r.Method == "DELETE" {
		for _, path := range []string{dest, s.customThumbnailOriginalPath(root, path)} {
			err = os.Remove(path)
			if err != nil && !os.IsNotExist(err) {
				fail(w, 500, "썸네일 삭제 실패")
				return
			}
		}
		jsonOut(w, map[string]bool{"ok": true})
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		fail(w, 413, "이미지는 5MB 이하로 선택하세요.")
		return
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 20000000 {
		fail(w, 400, "20메가픽셀 이하의 JPEG, PNG, GIF 이미지를 선택하세요.")
		return
	}
	// Bound simultaneous decodes using the same gate as generated thumbnails.
	select {
	case thumbnailGate <- struct{}{}:
		defer func() { <-thumbnailGate }()
	case <-r.Context().Done():
		return
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		fail(w, 400, "이미지를 읽을 수 없습니다.")
		return
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width > 640 || height > 640 {
		if width >= height {
			height = height * 640 / width
			width = 640
		} else {
			width = width * 640 / height
			height = 640
		}
	}
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	small := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			small.Set(x, y, img.At(bounds.Min.X+x*bounds.Dx()/width, bounds.Min.Y+y*bounds.Dy()/height))
		}
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		fail(w, 500, "썸네일 저장 실패")
		return
	}
	f, err := os.CreateTemp(filepath.Dir(dest), "upload-*.jpg")
	if err != nil {
		fail(w, 500, "썸네일 저장 실패")
		return
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	err = jpeg.Encode(f, small, &jpeg.Options{Quality: 85})
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		fail(w, 500, "썸네일 저장 실패")
		return
	}
	// Rename replaces atomically on Windows through Go's os.Rename implementation.
	if err = os.Rename(tmp, dest); err != nil {
		fail(w, 500, "썸네일 저장 실패")
		return
	}
	// Keep the uploaded image at its original dimensions for full-size viewing.
	originalPath := s.customThumbnailOriginalPath(root, path)
	originalFile, err := os.CreateTemp(filepath.Dir(dest), "original-*")
	if err != nil {
		fail(w, 500, "원본 썸네일 저장 실패")
		return
	}
	originalTemp := originalFile.Name()
	defer os.Remove(originalTemp)
	_, writeErr := originalFile.Write(data)
	closeErr = originalFile.Close()
	if writeErr != nil || closeErr != nil {
		fail(w, 500, "원본 썸네일 저장 실패")
		return
	}
	if err = os.Rename(originalTemp, originalPath); err != nil {
		fail(w, 500, "원본 썸네일 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
