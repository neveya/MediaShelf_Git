package main

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

//go:embed web.html
var assets embed.FS

type Root struct {
	FileOnly      bool      `json:"fileOnly,omitempty"`
	FileName      string    `json:"fileName,omitempty"`
	Kind          string    `json:"kind,omitempty"`
	Size          int64     `json:"size,omitempty"`
	Modified      time.Time `json:"modified,omitempty"`
	Created       time.Time `json:"created,omitempty"`
	Access        string    `json:"access,omitempty"`
	IndexDisabled bool      `json:"indexDisabled,omitempty"`
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Path          string    `json:"path"`
}
type Config struct {
	SharedNotes     []SharedNote         `json:"sharedNotes,omitempty"`
	NoteTrash       []DeletedSharedNote  `json:"noteTrash,omitempty"`
	NotesRevision   int64                `json:"notesRevision,omitempty"`
	FavoriteDates   map[string]time.Time `json:"favoriteDates,omitempty"`
	LANOnly         bool                 `json:"lanOnly"`
	TermsConsent    TermsConsent         `json:"termsConsent"`
	FavoriteFolders []FavoriteFolder     `json:"favoriteFolders,omitempty"`
	FavoriteGroups  []FavoriteGroup      `json:"favoriteGroups,omitempty"`
	FavoriteHistory []FavoriteEvent      `json:"favoriteHistory,omitempty"`
	FavoriteSchema  int                  `json:"favoriteSchema,omitempty"`
	Appearance      Appearance           `json:"appearance"`

	Port              int                `json:"port,omitempty"`
	AdminPort         int                `json:"adminPort,omitempty"`
	IconPath          string             `json:"iconPath,omitempty"`
	Recent            []RecentEntry      `json:"recent,omitempty"`
	RegisteredDevices []RegisteredDevice `json:"registeredDevices,omitempty"`
	RemoteControl     bool               `json:"remoteControl,omitempty"`
	ControlHash       string             `json:"controlHash,omitempty"`
	Paused            bool               `json:"paused,omitempty"`
	PasswordHash      string             `json:"passwordHash"`
	Roots             []Root             `json:"roots"`
	Favorites         []Favorite         `json:"favorites"`
	PageSize          int                `json:"pageSize"`
}
type Session struct {
	DeviceID string    `json:"deviceId,omitempty"`
	ID       string    `json:"id"`
	IP       string    `json:"ip"`
	UA       string    `json:"ua"`
	Device   string    `json:"device"`
	Seen     time.Time `json:"seen"`
	Expires  time.Time `json:"-"`
	Admin    bool      `json:"admin"`
	Protocol string    `json:"protocol"`
}
type Attempt struct {
	Count int
	Since time.Time
}
type Server struct {
	connectionsMu sync.Mutex
	connections   map[net.Conn]bool
	index         *IndexManager
	mu            sync.Mutex
	cfg           Config
	configPath    string
	sessions      map[string]*Session
	attempts      map[string]Attempt
	port          int
	adminPort     int
}

var processInstanceID = token()

func token() string {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func hash(p string) string { h := sha256.Sum256([]byte(p)); return hex.EncodeToString(h[:]) }
func (s *Server) save() error {
	b, e := json.MarshalIndent(s.cfg, "", "  ")
	if e != nil {
		return e
	}
	p := s.configPath + ".tmp"
	if e = os.WriteFile(p, b, 0600); e != nil {
		return e
	}
	return os.Rename(p, s.configPath)
}
func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, code int, msg string) { http.Error(w, msg, code) }
func ipOf(r *http.Request) string                      { h, _, _ := net.SplitHostPort(r.RemoteAddr); return h }
func (s *Server) handler(admin bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !admin && !s.networkAllowed(r) {
			fail(w, 403, "내부 네트워크 전용 모드입니다.")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' blob:; media-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'")
		if !admin && (r.URL.Path == "/dav" || strings.HasPrefix(r.URL.Path, "/dav/")) {
			s.dav(w, r)
			return
		}
		if admin {
			h, _, e := net.SplitHostPort(r.Host)
			if e != nil || (h != "127.0.0.1" && h != "localhost") {
				fail(w, 403, "관리 화면은 localhost에서만 사용할 수 있습니다.")
				return
			}
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if o := r.Header.Get("Origin"); o != "" {
				u, e := url.Parse(o)
				if e != nil || u.Host != r.Host {
					fail(w, 403, "다른 출처의 요청은 허용하지 않습니다.")
					return
				}
			}
			if r.Header.Get("X-Media-Request") != "1" {
				fail(w, 403, "요청 헤더 누락")
				return
			}
		}
		if r.URL.Path == "/" && r.Method == "GET" {
			b, _ := assets.ReadFile("web.html")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(b)
			return
		}
		if r.URL.Path == "/api/login" && r.Method == "POST" {
			s.login(w, r, admin)
			return
		}
		cookieName := "media_session"
		if admin {
			cookieName = "media_admin"
		}
		c, e := r.Cookie(cookieName)
		if e != nil {
			fail(w, 401, "로그인이 필요합니다.")
			return
		}
		s.mu.Lock()
		sess, ok := s.sessions[c.Value]
		if !ok || sess.Admin != admin || time.Now().After(sess.Expires) {
			s.mu.Unlock()
			fail(w, 401, "다시 로그인하세요.")
			return
		}
		sess.Seen = time.Now()
		registeredID := sess.DeviceID
		s.mu.Unlock()
		if !admin {
			if !s.browserDeviceValid(r, registeredID) {
				fail(w, 401, "기기 등록을 위해 다시 로그인하세요.")
				return
			}
			r = withDevice(r, registeredID)
			if !s.approved(registeredID) && r.URL.Path != "/api/device-status" && r.URL.Path != "/api/device-request" && r.URL.Path != "/api/info" && r.URL.Path != "/api/logout" && r.URL.Path != "/api/heartbeat" {
				fail(w, 403, "관리자 기기 승인이 필요합니다.")
				return
			}
		}
		r = s.withPolicy(r, admin)
		if !admin && mediaEndpoint(r.URL.Path) {
			if s.isPaused() {
				w.Header().Set("Retry-After", "60")
				fail(w, 503, "파일 제공이 일시 중지되었습니다.")
				return
			}
			if r.URL.Path != "/api/favorites" && r.URL.Path != "/api/recent" && r.URL.Path != "/api/favorite-folders" && r.URL.Path != "/api/favorite-groups" && r.URL.Path != "/api/favorite-history" {
				w = s.guardDevice(&pauseWriter{w, s}, r)
			}
		}
		switch r.URL.Path {
		case "/api/notes":
			s.sharedNotes(w, r)
		case "/api/notes/trash":
			s.sharedNotesTrash(w, r)
		case "/api/notes/export":
			s.exportSharedNotes(w, r)
		case "/api/custom-thumbnail":
			s.customThumbnail(w, r)
		case "/api/device-status":
			s.deviceStatus(w, r)
		case "/api/device-request":
			s.deviceRequest(w, r)
		case "/api/device-dav":
			s.deviceDAV(w, r)
		case "/api/favorite-folders":
			s.favoriteFolders(w, r, can(r, "favorites"))
		case "/api/favorite-groups":
			s.favoriteGroups(w, r, can(r, "favorites"))
		case "/api/favorite-history":
			if r.Method != "GET" && !can(r, "favorites") {
				fail(w, 403, "즐겨찾기 관리 권한이 필요합니다.")
				return
			}
			s.favoriteHistory(w, r)
		case "/api/appearance":
			s.appearance(w, r, admin)
		case "/api/network-policy":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.networkPolicy(w, r)
		case "/api/terms":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.termsInfo(w, r)
		case "/api/startup-settings":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.startupSettings(w, r)
		case "/api/runtime-settings":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.runtimeSettings(w, r)
		case "/api/revoke-all":
			if !can(r, "sessions") {
				fail(w, 403, "관리자 전용")
				return
			}
			s.revokeAll(w, r)
		case "/api/registrations":
			if !can(r, "approveDevices") {
				fail(w, 403, "관리자 전용")
				return
			}
			s.registrations(w, r)
		case "/api/control":
			s.control(w, r, admin)
		case "/api/control-settings":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.controlSettings(w, r)
		case "/api/index":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.indexAPI(w, r)
		case "/api/settings":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.settings(w, r)
		case "/api/password":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.password(w, r)
		case "/api/recent":
			s.recent(w, r)
		case "/api/favorites/export":
			s.favoriteExport(w, r)
		case "/api/favorites/preview":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.favoritePreview(w, r)
		case "/api/favorites/bulk":
			if !can(r, "favorites") {
				fail(w, 403, "즐겨찾기 관리 권한이 필요합니다.")
				return
			}
			s.favoriteBulk(w, r)
		case "/api/favorites":
			if r.Method != "GET" && !can(r, "favorites") {
				fail(w, 403, "즐겨찾기 관리 권한이 필요합니다.")
				return
			}
			s.favorites(w, r)
		case "/api/search":
			s.search(w, r)
		case "/api/thumb":
			s.thumb(w, r)
		case "/api/network":
			if !can(r, "sessions") {
				fail(w, 403, "관리자 전용")
				return
			}
			jsonOut(w, map[string]any{"port": s.port, "addresses": networkAddresses(s.port), "protocol": "HTTP / WebDAV (read-only)", "version": "1.42.11"})
		case "/api/logout":
			if r.Method != "POST" {
				fail(w, 405, "POST required")
				return
			}
			s.mu.Lock()
			delete(s.sessions, c.Value)
			s.mu.Unlock()
			jsonOut(w, map[string]bool{"ok": true})
		case "/api/info":
			s.mu.Lock()
			roots := append([]Root{}, s.cfg.Roots...)
			pageSize := s.cfg.PageSize
			if pageSize < 10 || pageSize > 50 || pageSize%10 != 0 {
				pageSize = 50
			}
			s.mu.Unlock()
			if !admin {
				visible := []Root{}
				for _, root := range roots {
					if s.referenceAllowed(r, root.ID, "", true) {
						// Authorized clients may see the shared root physical path.
						visible = append(visible, root)
					}
				}
				roots = visible
				if s.isPaused() {
					roots = []Root{}
				}
			}
			for i := range roots {
				if roots[i].FileOnly {
					roots[i].FileName = filepath.Base(roots[i].Path)
					roots[i].Kind = kind(roots[i].Path)
					if st, err := os.Stat(roots[i].Path); err == nil && st.Mode().IsRegular() {
						roots[i].Size = st.Size()
						roots[i].Modified = st.ModTime()
						roots[i].Created = fileCreated(st)
					}
				}
			}
			jsonOut(w, map[string]any{"admin": admin, "roots": roots, "pageSize": pageSize, "permissions": r.Context().Value(permissionsContextKey{}), "deviceId": deviceID(r), "instanceID": processInstanceID})
		case "/api/heartbeat":
			if r.Method != "POST" {
				fail(w, 405, "POST required")
				return
			}
			var v struct {
				Device string `json:"device"`
			}
			json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&v)
			s.mu.Lock()
			sess.Device = v.Device
			s.mu.Unlock()
			jsonOut(w, map[string]any{"ok": true, "instanceID": processInstanceID})
		case "/api/pick-folder":
			if !admin {
				fail(w, 403, "관리자 전용")
				return
			}
			s.pickFolder(w, r)
		case "/api/folder-download":
			s.folderDownload(w, r)
		case "/api/roots", "/api/file-shares":
			if !admin && !(r.Method == "PATCH" && can(r, "renameRoots")) {
				fail(w, 403, "관리자 전용")
				return
			}
			s.roots(w, r)
		case "/api/devices":
			if !can(r, "sessions") {
				fail(w, 403, "관리자 전용")
				return
			}
			s.mu.Lock()
			list := []Session{}
			for k, v := range s.sessions {
				if time.Now().After(v.Expires) {
					delete(s.sessions, k)
					continue
				}
				if admin || !v.Admin {
					list = append(list, *v)
				}
			}
			s.mu.Unlock()
			jsonOut(w, list)
		case "/api/revoke":
			if !can(r, "sessions") || r.Method != "POST" {
				fail(w, 403, "관리자 전용")
				return
			}
			var v struct {
				ID string `json:"id"`
			}
			json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&v)
			s.mu.Lock()
			if target := s.sessions[v.ID]; target != nil && target.Admin {
				s.mu.Unlock()
				fail(w, 403, "관리자 세션은 종료할 수 없습니다.")
				return
			}
			delete(s.sessions, v.ID)
			s.mu.Unlock()
			jsonOut(w, map[string]bool{"ok": true})
		case "/api/list":
			s.list(w, r)
		case "/api/comic":
			s.comic(w, r, false)
		case "/api/page":
			s.comic(w, r, true)
		case "/api/file":
			s.file(w, r)
		default:
			fail(w, 404, "찾을 수 없습니다.")
		}
	})
}
func (s *Server) login(w http.ResponseWriter, r *http.Request, admin bool) {
	ip := ipOf(r)
	s.mu.Lock()
	a := s.attempts[ip]
	if time.Since(a.Since) > time.Minute {
		a = Attempt{Since: time.Now()}
	}
	if a.Count >= 10 {
		s.mu.Unlock()
		fail(w, 429, "잠시 후 다시 시도하세요.")
		return
	}
	a.Count++
	s.attempts[ip] = a
	expected := s.cfg.PasswordHash
	s.mu.Unlock()
	var v struct {
		Password string `json:"password"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&v) != nil {
		fail(w, 400, "잘못된 입력")
		return
	}
	if !verifyPassword(v.Password, expected) {
		fail(w, 401, "비밀번호가 맞지 않습니다.")
		return
	}
	id := token()
	sess := &Session{ID: id, IP: ip, UA: r.UserAgent(), Seen: time.Now(), Expires: time.Now().Add(24 * time.Hour), Admin: admin}
	s.mu.Lock()
	if s.cfg.PasswordHash != expected {
		s.mu.Unlock()
		fail(w, 401, "비밀번호가 변경되었습니다. 다시 로그인하세요.")
		return
	}
	if !admin {
		var err error
		sess.DeviceID, err = s.registerBrowser(w, r)
		if err != nil {
			s.mu.Unlock()
			fail(w, 500, "기기 등록 저장 실패 또는 등록 개수 초과")
			return
		}
	}
	s.sessions[id] = sess
	delete(s.attempts, ip)
	s.mu.Unlock()
	name := "media_session"
	if admin {
		name = "media_admin"
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400, Secure: r.TLS != nil})
	jsonOut(w, map[string]bool{"ok": true})
}
func (s *Server) roots(w http.ResponseWriter, r *http.Request) {
	var v Root
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&v) != nil {
		fail(w, 400, "잘못된 입력")
		return
	}
	if !localAdmin(r) && (!can(r, "renameRoots") || r.Method != "PATCH" || !s.referenceAllowed(r, v.ID, "", true)) {
		fail(w, 403, "접근 가능한 공유 폴더의 이름만 수정할 수 있습니다.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := append([]Root{}, s.cfg.Roots...)
	if v.Access != "" && v.Access != "visible" && v.Access != "hidden" && v.Access != "denied" {
		fail(w, 400, "폴더 권한 값 오류")
		return
	}
	if r.Method == "POST" {
		v.FileOnly = r.URL.Path == "/api/file-shares"
		if v.FileOnly {
			v.IndexDisabled = true
		}
		p, e := filepath.Abs(v.Path)
		if e != nil {
			fail(w, 400, "폴더 경로 오류")
			return
		}
		p, e = filepath.EvalSymlinks(p)
		if e != nil {
			fail(w, 400, "폴더를 찾을 수 없습니다.")
			return
		}
		st, e := os.Stat(p)
		if e != nil || (v.FileOnly && !st.Mode().IsRegular()) || (!v.FileOnly && !st.IsDir()) {
			fail(w, 400, "등록 유형에 맞는 파일 또는 폴더를 지정하세요.")
			return
		}
		for _, root := range s.cfg.Roots {
			if strings.EqualFold(root.Path, p) {
				fail(w, 400, "이미 등록한 폴더입니다.")
				return
			}
		}
		v.Path = p
		v.ID = token()[:12]
		if strings.TrimSpace(v.Name) == "" {
			v.Name = filepath.Base(p)
		}
		s.cfg.Roots = append(s.cfg.Roots, v)
	} else if r.Method == "PATCH" {
		name := strings.TrimSpace(v.Name)
		if name == "" || len([]rune(name)) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			fail(w, 400, "표시 이름은 제어문자 없이 1~80자로 입력하세요.")
			return
		}
		found := false
		for i := range s.cfg.Roots {
			if s.cfg.Roots[i].ID == v.ID {
				s.cfg.Roots[i].Name = name
				found = true
				break
			}
		}
		if !found {
			fail(w, 404, "공유 폴더 없음")
			return
		}
	} else if r.Method == "PUT" {
		found := false
		for i := range s.cfg.Roots {
			if s.cfg.Roots[i].ID == v.ID {
				s.cfg.Roots[i].Access = v.Access
				s.cfg.Roots[i].IndexDisabled = v.IndexDisabled || s.cfg.Roots[i].FileOnly
				found = true
				break
			}
		}
		if !found {
			fail(w, 404, "공유 폴더 없음")
			return
		}
	} else if r.Method == "DELETE" {
		next := []Root{}
		for _, root := range s.cfg.Roots {
			if root.ID != v.ID {
				next = append(next, root)
			}
		}
		s.cfg.Roots = next
	} else {
		fail(w, 405, "지원하지 않는 메서드")
		return
	}
	if e := s.save(); e != nil {
		log.Printf("설정 저장 실패: %v", e)
		s.cfg.Roots = old
		fail(w, 500, "설정 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
func (s *Server) resolve(r *http.Request) (string, error) {
	id := r.URL.Query().Get("root")
	rel := r.URL.Query().Get("path")
	if filepath.IsAbs(rel) || strings.Contains(rel, ":") {
		return "", errors.New("invalid path")
	}
	s.mu.Lock()
	base := ""
	fileOnly := false
	for _, v := range s.cfg.Roots {
		if v.ID == id {
			base = v.Path
			fileOnly = v.FileOnly
			break
		}
	}
	s.mu.Unlock()
	if base == "" {
		return "", errors.New("missing root")
	}
	if fileOnly && rel != "" && rel != "." {
		return "", errors.New("single file share")
	}
	p, e := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(rel)))
	if e != nil {
		return "", e
	}
	if fileOnly {
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || !strings.EqualFold(filepath.Clean(base), filepath.Clean(p)) {
			return "", errors.New("single file changed or redirected")
		}
	}
	rp, e := filepath.Rel(base, p)
	if e != nil || rp == ".." || strings.HasPrefix(rp, ".."+string(filepath.Separator)) {
		return "", errors.New("outside root")
	}
	if !s.accessAllowed(r, p, false) {
		return "", errors.New("access denied")
	}
	return p, nil
}
func imageArchive(p string) bool {
	return kind(p) == "comic" || strings.EqualFold(filepath.Ext(p), ".zip")
}
func kind(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".cbz":
		return "comic"
	case ".mp4", ".m4v", ".webm", ".ogv", ".mov", ".mkv":
		return "video"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".bmp":
		return "image"
	case ".mp3", ".m4a", ".flac", ".wav", ".ogg", ".aac", ".opus":
		return "audio"
	case ".pdf", ".txt", ".md", ".doc", ".docx", ".xls", ".xlsx", ".csv", ".ppt", ".pptx", ".epub":
		return "document"
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".cbr":
		return "archive"
	}
	return "file"
}
func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	p, e := s.resolve(r)
	if e != nil {
		fail(w, 404, "폴더가 없거나 접근할 수 없습니다.")
		return
	}
	entries, e := os.ReadDir(p)
	if e != nil {
		fail(w, 400, "폴더를 열 수 없습니다.")
		return
	}
	type Item struct {
		Created  time.Time `json:"created"`
		Name     string    `json:"name"`
		Kind     string    `json:"kind"`
		Size     int64     `json:"size"`
		Modified time.Time `json:"modified"`
	}
	items := []Item{}
	for _, f := range entries {
		child, err := s.resolve(childRequest(r, r.URL.Query().Get("root"), filepath.ToSlash(filepath.Join(r.URL.Query().Get("path"), f.Name()))))
		if err != nil || !s.accessAllowed(r, child, true) {
			continue
		}
		st, err := os.Stat(child)
		if err != nil || (!st.IsDir() && !st.Mode().IsRegular()) {
			continue
		}
		k := kind(f.Name())
		if st.IsDir() {
			k = "folder"
		}
		if k != "" {
			items = append(items, Item{fileCreated(st), f.Name(), k, st.Size(), st.ModTime()})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if (items[i].Kind == "folder") != (items[j].Kind == "folder") {
			return items[i].Kind == "folder"
		}
		return natural(items[i].Name, items[j].Name)
	})
	jsonOut(w, items)
}
func natural(a, b string) bool {
	a = strings.ToLower(a)
	b = strings.ToLower(b)
	for len(a) > 0 && len(b) > 0 {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			i, j := 0, 0
			for i < len(a) && a[i] >= '0' && a[i] <= '9' {
				i++
			}
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			x, y := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if len(x) != len(y) {
				return len(x) < len(y)
			}
			if x != y {
				return x < y
			}
			a = a[i:]
			b = b[j:]
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a = a[1:]
		b = b[1:]
	}
	return len(a) < len(b)
}
func (s *Server) comic(w http.ResponseWriter, r *http.Request, page bool) {
	p, e := s.resolve(r)
	if e != nil || !imageArchive(p) {
		fail(w, 404, "CBZ/ZIP을 찾을 수 없습니다.")
		return
	}
	z, e := zip.OpenReader(p)
	if e != nil {
		fail(w, 400, "압축 파일을 읽을 수 없습니다.")
		return
	}
	defer z.Close()
	files := []*zip.File{}
	for _, f := range z.File {
		if !f.FileInfo().IsDir() && kind(f.Name) == "image" && !strings.HasPrefix(f.Name, "__MACOSX/") {
			files = append(files, f)
		}
	}
	if len(files) > 20000 {
		fail(w, 413, "페이지 수 제한 초과")
		return
	}
	sort.SliceStable(files, func(i, j int) bool { return natural(files[i].Name, files[j].Name) })
	if !page {
		jsonOut(w, map[string]int{"pages": len(files)})
		return
	}
	n, e := strconv.Atoi(r.URL.Query().Get("page"))
	if e != nil || n < 0 || n >= len(files) {
		fail(w, 400, "페이지 번호 오류")
		return
	}
	f := files[n]
	if f.UncompressedSize64 > 64<<20 {
		fail(w, 413, "이미지 크기 제한: 64MB")
		return
	}
	rd, e := f.Open()
	if e != nil {
		fail(w, 400, "이미지 읽기 실패")
		return
	}
	defer rd.Close()
	w.Header().Set("Content-Type", imageType(f.Name))
	io.Copy(w, io.LimitReader(rd, 64<<20))
}
func imageType(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".bmp":
		return "image/bmp"
	}
	return "application/octet-stream"
}
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	p, e := s.resolve(r)
	k := kind(p)
	if e != nil {
		fail(w, 404, "파일을 찾을 수 없습니다.")
		return
	}
	f, e := os.Open(p)
	if e != nil {
		fail(w, 404, "파일 없음")
		return
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		fail(w, 404, "파일 없음")
		return
	}
	if k == "image" {
		w.Header().Set("Content-Type", imageType(p))
	}
	if k == "audio" {
		types := map[string]string{".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".flac": "audio/flac", ".wav": "audio/wav", ".ogg": "audio/ogg", ".aac": "audio/aac", ".opus": "audio/ogg"}
		w.Header().Set("Content-Type", types[strings.ToLower(filepath.Ext(p))])
	}
	if (k != "image" && k != "video" && k != "audio") || r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": st.Name()}))
	}
	if r.Method == "GET" && r.URL.Query().Get("download") == "1" {
		s.recordRecent(r, r.URL.Query().Get("root"), r.URL.Query().Get("path"))
	}
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}
func main() {
	port := flag.Int("port", 0, "감상 서버 포트")
	adminPort := flag.Int("admin-port", 0, "로컬 관리 포트")
	data := flag.String("data", "", "설정 저장 폴더")
	noBrowser := flag.Bool("no-browser", false, "브라우저 자동 열기 해제")
	reset := flag.Bool("reset-password", false, "접속 비밀번호 재발급")
	showLog := flag.Bool("show-log", false, "트레이 실행과 함께 로그 창 표시")
	console := flag.Bool("console", false, "트레이 대신 콘솔 실행")
	flag.Parse()
	if *console {
		ensureConsole()
	} else {
		captureLog()
	}
	if *data == "" {
		ex, e := os.Executable()
		if e != nil {
			startupError(e.Error())
			return
		}
		*data = filepath.Join(filepath.Dir(ex), "MediaShelf-data")
	}
	if e := os.MkdirAll(*data, 0700); e != nil {
		startupError(e.Error())
		return
	}
	s := &Server{configPath: filepath.Join(*data, "config.json"), sessions: map[string]*Session{}, attempts: map[string]Attempt{}}
	b, e := os.ReadFile(s.configPath)
	fresh := os.IsNotExist(e)
	if e != nil && !fresh {
		startupError(e.Error())
		return
	}
	s.cfg, e = decodeConfig(b, fresh)
	if e != nil {
		startupError("설정 파일 오류: " + e.Error())
		return
	}

	accepted, err := s.ensureTerms(showTermsDialog)
	if err != nil {
		startupError("이용 조건 동의 저장 실패: " + err.Error())
		return
	}
	if !accepted {
		return
	}
	if !fresh && s.cfg.FavoriteSchema < 2 {
		backup, err := os.OpenFile(filepath.Join(*data, "config.pre-v1.19.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			_, err = backup.Write(b)
			closeErr := backup.Close()
			if err == nil {
				err = closeErr
			}
		} else if os.IsExist(err) {
			err = nil
		}
		if err != nil {
			startupError("이전 설정 백업 실패: " + err.Error())
			return
		}
	}
	if s.migrateDeviceRequests() {
		if e = s.save(); e != nil {
			startupError("기기 요청 이전 저장 실패: " + e.Error())
			return
		}
	}
	if s.migrateFavoritesLocked() {
		if e = s.save(); e != nil {
			startupError("즐겨찾기 이전 저장 실패: " + e.Error())
			return
		}
	}
	s.mu.Lock()
	e = s.pruneNoteTrashLocked(time.Now())
	s.mu.Unlock()
	if e != nil {
		startupError("메모 휴지통 정리 실패: " + e.Error())
		return
	}
	go s.runNoteTrashMaintenance()
	fmt.Print("\n  MEDIASHELF 1.42.11 · 개인 미디어 서버\n\n")
	initialPassword := ""
	if fresh || *reset || s.cfg.PasswordHash == "" {
		password := token()[:20]
		initialPassword = password
		s.cfg.PasswordHash, e = passwordHash(password)
		if e != nil {
			startupError(e.Error())
			return
		}
		if e = s.save(); e != nil {
			startupError(e.Error())
			return
		}
		fmt.Println("접속 비밀번호 (보관하세요):", password)
	} else {
		fmt.Println("기존 비밀번호를 사용하세요. 재발급: MediaShelf.exe --reset-password")
	}
	if *port == 0 {
		*port = s.cfg.Port
		if *port == 0 {
			*port = 8787
		}
	}
	if *adminPort == 0 {
		*adminPort = s.cfg.AdminPort
		if *adminPort == 0 {
			*adminPort = 8788
		}
	}
	if !validPorts(*port, *adminPort) {
		startupError("포트는 서로 다른 1~65535 값이어야 합니다.")
		return
	}
	s.adminPort = *adminPort
	s.index = newIndexManager(s)
	defer s.index.Close()
	s.port = *port
	public, e := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", *port))
	if e != nil {
		startupError(listenFailure("감상", *port, e))
		return
	}
	local, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *adminPort))
	if e != nil {
		public.Close()
		startupError(listenFailure("관리", *adminPort, e))
		return
	}
	adminURL := fmt.Sprintf("http://127.0.0.1:%d", *adminPort)
	fmt.Println("관리 화면:", adminURL)
	fmt.Printf("이 PC에서 감상: http://localhost:%d\n", *port)
	for _, a := range networkAddresses(*port) {
		label := "다른 기기에서 접속"
		if a.Virtual {
			label = "가상 어댑터 (일반 Wi-Fi 접속용 아님)"
		}
		fmt.Printf("%s [%s]: %s\n", label, a.Interface, a.URL)
	}
	fmt.Printf("WebDAV: http://서버IP:%d/dav/ (승인된 브라우저에서 기기별 WebDAV 연결 정보 발급)\n", *port)
	fmt.Printf("%d는 서버 PC 전용 관리 포트입니다.\n", *adminPort)
	publicServer := &http.Server{ConnState: s.trackConnection, Handler: s.handler(false), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	adminServer := &http.Server{Handler: s.handler(true), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		publicServer.Shutdown(ctx)
		adminServer.Shutdown(ctx)
		publicServer.Close()
		adminServer.Close()
	}()
	go func() {
		if err := publicServer.Serve(public); err != nil && err != http.ErrServerClosed {
			log.Print(err)
		}
	}()
	go func() {
		if err := adminServer.Serve(local); err != nil && err != http.ErrServerClosed {
			log.Print(err)
		}
	}()
	if !*noBrowser {
		openBrowser(adminURL)
	}
	if *console {
		fmt.Println("Ctrl+C로 종료합니다.")
		select {}
	}
	if err := runTray(adminURL, s.cfg.IconPath, initialPassword, *showLog); err != nil {
		startupError(err.Error())
	}
}
