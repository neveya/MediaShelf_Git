package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Favorite struct {
	Group string `json:"group,omitempty"`
	Root  string `json:"root"`
	Path  string `json:"path"`
	Name  string `json:"name,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

var thumbnailGate = make(chan struct{}, 2)

type MediaItem struct {
	Created  time.Time `json:"created"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Path     string    `json:"path"`
	Root     string    `json:"root"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}
type Address struct {
	Interface string `json:"interface"`
	URL       string `json:"url"`
	Virtual   bool   `json:"virtual"`
}

func networkAddresses(port int) []Address {
	result := []Address{}
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil || n.IP.IsLinkLocalUnicast() {
				continue
			}
			name := strings.ToLower(iface.Name)
			virtual := strings.Contains(name, "vethernet") || strings.Contains(name, "virtual") || strings.Contains(name, "vmware") || strings.Contains(name, "vpn")
			result = append(result, Address{iface.Name, "http://" + net.JoinHostPort(n.IP.String(), strconv.Itoa(port)), virtual})
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return !result[i].Virtual && result[j].Virtual })
	return result
}
func requestPath(root, path string) *http.Request {
	return &http.Request{URL: &url.URL{RawQuery: url.Values{"root": {root}, "path": {path}}.Encode()}}
}
func matchesFileFilter(name, k, typ, ext string, folders bool) bool {
	if k == "folder" {
		return folders
	}
	if typ != "" && typ != "all" && typ != k {
		return false
	}
	parts := strings.FieldsFunc(strings.ToLower(ext), func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\t' || c == '\n' })
	valid := 0
	for _, p := range parts {
		p = strings.TrimPrefix(strings.TrimPrefix(p, "*"), ".")
		if p == "" {
			continue
		}
		valid++
		if strings.HasSuffix(strings.ToLower(name), "."+p) {
			return true
		}
	}
	return valid == 0
}
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if q == "" || len(q) > 300 {
		fail(w, 400, "검색어를 입력하세요 (최대 300바이트).")
		return
	}
	base, e := s.resolve(r)
	if e != nil {
		fail(w, 404, "폴더 없음")
		return
	}
	st, e := os.Stat(base)
	if e == nil && st.Mode().IsRegular() {
		items := []MediaItem{}
		if s.accessAllowed(r, base, true) && strings.Contains(strings.ToLower(st.Name()), q) && matchesFileFilter(st.Name(), kind(base), r.URL.Query().Get("type"), r.URL.Query().Get("ext"), false) {
			items = append(items, MediaItem{fileCreated(st), st.Name(), kind(base), "", r.URL.Query().Get("root"), st.Size(), st.ModTime()})
		}
		jsonOut(w, map[string]any{"items": items, "visited": 1, "matched": len(items), "skipped": 0, "done": true, "truncated": false})
		return
	}
	if e != nil || !st.IsDir() {
		fail(w, 400, "폴더를 선택하세요.")
		return
	}
	if s.indexedSearch(w, r, q) {
		return
	}
	root := r.URL.Query().Get("root")
	prefix := r.URL.Query().Get("path")
	items := []MediaItem{}
	visited := 0
	stream := r.URL.Query().Get("stream") == "1"
	matched, skipped := 0, 0
	lastFlush := time.Now()
	var writeErr error
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("X-Accel-Buffering", "no")
	}
	flush := func(done bool) {
		if !stream {
			return
		}
		writeErr = json.NewEncoder(w).Encode(map[string]any{"items": items, "visited": visited, "matched": matched, "skipped": skipped, "done": done})
		items = []MediaItem{}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		lastFlush = time.Now()
	}
	if stream {
		flush(false)
	}
	recursive := r.URL.Query().Get("recursive") != "0"
	filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if r.Context().Err() != nil || writeErr != nil {
			return fs.SkipAll
		}
		visited++
		if stream && (len(items) >= 100 || time.Since(lastFlush) > 300*time.Millisecond) {
			flush(false)
		}
		if err != nil {
			skipped++
			return nil
		}
		if p == base {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, e := filepath.Rel(base, p)
		if e != nil {
			return nil
		}
		k := kind(p)
		if d.IsDir() {
			k = "folder"
		}
		if strings.Contains(strings.ToLower(d.Name()), q) && matchesFileFilter(d.Name(), k, r.URL.Query().Get("type"), r.URL.Query().Get("ext"), r.URL.Query().Get("folders") != "0") {
			rp := filepath.ToSlash(filepath.Join(prefix, rel))
			if resolved, err := s.resolve(childRequest(r, root, rp)); err == nil && s.accessAllowed(r, resolved, true) {
				info, err := os.Stat(resolved)
				if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
					items = append(items, MediaItem{fileCreated(info), d.Name(), k, rp, root, info.Size(), info.ModTime()})
					matched++
				}
			}
		}
		if d.IsDir() && !recursive {
			return fs.SkipDir
		}
		return nil
	})
	if stream {
		if writeErr == nil && r.Context().Err() == nil {
			flush(true)
		}
		return
	}
	jsonOut(w, map[string]any{"items": items, "truncated": false, "visited": visited, "matched": matched, "skipped": skipped})
}
func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	p, e := s.resolve(r)
	if e != nil {
		fail(w, 404, "파일 없음")
		return
	}
	var rd io.ReadCloser
	var z *zip.ReadCloser
	select {
	case thumbnailGate <- struct{}{}:
		defer func() { <-thumbnailGate }()
	case <-r.Context().Done():
		return
	}
	if imageArchive(p) {
		z, e = zip.OpenReader(p)
		if e != nil {
			fail(w, 400, "CBZ 오류")
			return
		}
		defer z.Close()
		files := []*zip.File{}
		for _, f := range z.File {
			if kind(f.Name) == "image" && !f.FileInfo().IsDir() && !strings.HasPrefix(f.Name, "__MACOSX/") {
				files = append(files, f)
			}
		}
		sort.SliceStable(files, func(i, j int) bool { return natural(files[i].Name, files[j].Name) })
		page := 0
		if value := r.URL.Query().Get("page"); value != "" {
			page, e = strconv.Atoi(value)
			if e != nil {
				fail(w, 400, "페이지 번호 오류")
				return
			}
		}
		if page < 0 || page >= len(files) || len(files) > 20000 || files[page].UncompressedSize64 > 64<<20 {
			fail(w, 415, "표지 없음")
			return
		}
		rd, e = files[page].Open()
	} else if kind(p) == "image" {
		rd, e = os.Open(p)
	} else {
		fail(w, 415, "이미지 형식이 아닙니다.")
		return
	}
	if e != nil {
		fail(w, 400, "읽기 실패")
		return
	}
	defer rd.Close()
	data, e := io.ReadAll(io.LimitReader(rd, (64<<20)+1))
	if e != nil || len(data) > 64<<20 {
		fail(w, 413, "이미지가 너무 큽니다.")
		return
	}
	cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil {
		fail(w, 415, "브라우저 미리보기 사용")
		return
	}
	if int64(cfg.Width)*int64(cfg.Height) > 40_000_000 {
		fail(w, 413, "이미지 해상도 제한")
		return
	}
	img, _, e := image.Decode(bytes.NewReader(data))
	if e != nil {
		fail(w, 415, "이미지 해독 실패")
		return
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	scale := float64(320) / float64(width)
	if float64(240)/float64(height) < scale {
		scale = float64(240) / float64(height)
	}
	if scale > 1 {
		scale = 1
	}
	tw, th := int(float64(width)*scale), int(float64(height)*scale)
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	out := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		for x := 0; x < tw; x++ {
			c := color.NRGBAModel.Convert(img.At(bounds.Min.X+x*width/tw, bounds.Min.Y+y*height/th)).(color.NRGBA)
			a := uint32(c.A)
			out.SetRGBA(x, y, color.RGBA{uint8((uint32(c.R)*a + 25*(255-a)) / 255), uint8((uint32(c.G)*a + 33*(255-a)) / 255), uint8((uint32(c.B)*a + 39*(255-a)) / 255), 255})
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	jpeg.Encode(w, out, &jpeg.Options{Quality: 78})
}
