package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
)

type RegisteredDevice struct {
	Alias       string            `json:"alias"`
	Permissions map[string]bool   `json:"permissions"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Status      string            `json:"status"`
	Grants      map[string]string `json:"grants"`
	TokenHash   string            `json:"tokenHash,omitempty"`
	DAVHash     string            `json:"davHash,omitempty"`
	Created     time.Time         `json:"created"`
	IP          string            `json:"ip"`
	UA          string            `json:"ua"`
	Version     int               `json:"version"`
}
type deviceContextKey struct{}
type deviceRevisionKey struct{}

func deviceID(r *http.Request) string {
	id, _ := r.Context().Value(deviceContextKey{}).(string)
	return id
}
func withDevice(r *http.Request, id string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), deviceContextKey{}, id))
}
func (s *Server) deviceLocked(id string) *RegisteredDevice {
	for i := range s.cfg.RegisteredDevices {
		if s.cfg.RegisteredDevices[i].ID == id {
			return &s.cfg.RegisteredDevices[i]
		}
	}
	return nil
}
func cloneDevice(d *RegisteredDevice) RegisteredDevice {
	v := *d
	v.Permissions = copyPermissions(d.Permissions)
	v.TokenHash = ""
	v.DAVHash = ""
	v.Grants = map[string]string{}
	for k, p := range d.Grants {
		v.Grants[k] = p
	}
	return v
}
func deviceTokenMatches(d *RegisteredDevice, value string) bool {
	return value != "" && subtle.ConstantTimeCompare([]byte(d.TokenHash), []byte(hash(value))) == 1
}

// Called while holding Server.mu, only after successful shared-password login.
func (s *Server) registerBrowser(w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie("media_device"); err == nil {
		for i := range s.cfg.RegisteredDevices {
			d := &s.cfg.RegisteredDevices[i]
			if deviceTokenMatches(d, c.Value) {
				http.SetCookie(w, &http.Cookie{Name: "media_device", Value: c.Value, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 31536000, Secure: r.TLS != nil})
				return d.ID, nil
			}
		}
	}
	if len(s.cfg.RegisteredDevices) >= 500 {
		return "", http.ErrNotSupported
	}
	secret := token()
	d := RegisteredDevice{ID: token()[:16], Name: "", Status: "draft", Grants: map[string]string{}, TokenHash: hash(secret), Created: time.Now(), IP: ipOf(r), UA: r.UserAgent(), Version: 1}
	s.cfg.RegisteredDevices = append(s.cfg.RegisteredDevices, d)
	if err := s.save(); err != nil {
		s.cfg.RegisteredDevices = s.cfg.RegisteredDevices[:len(s.cfg.RegisteredDevices)-1]
		return "", err
	}
	http.SetCookie(w, &http.Cookie{Name: "media_device", Value: secret, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 31536000, Secure: r.TLS != nil})
	return d.ID, nil
}
func (s *Server) browserDeviceValid(r *http.Request, id string) bool {
	c, e := r.Cookie("media_device")
	if e != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deviceLocked(id)
	return d != nil && deviceTokenMatches(d, c.Value)
}
func (s *Server) approved(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deviceLocked(id)
	return d != nil && d.Status == "approved"
}
func (s *Server) deviceStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deviceLocked(deviceID(r))
	if d == nil {
		fail(w, 401, "기기를 다시 등록하세요.")
		return
	}
	v := cloneDevice(d)
	v.Grants = nil
	jsonOut(w, v)
}
func validDeviceName(name string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 180 && strings.IndexFunc(name, unicode.IsControl) < 0
}
func (s *Server) deviceRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&v) != nil || !validDeviceName(v.Name) {
		fail(w, 400, "기기 이름을 공백 없이 시작하는 180바이트 이내의 이름으로 입력하세요.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deviceLocked(deviceID(r))
	if d == nil {
		fail(w, 401, "다시 로그인하여 요청하세요.")
		return
	}
	old := *d
	d.Name = strings.TrimSpace(v.Name)
	if d.Status != "approved" {
		if d.Status != "pending" {
			d.Grants = map[string]string{}
			d.Permissions = nil
			d.DAVHash = ""
		}
		d.Status = "pending"
	}
	d.Version++
	if err := s.save(); err != nil {
		*d = old
		fail(w, 500, "기기 이름 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
func (s *Server) registrations(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	admin := localAdmin(r)
	actor := s.deviceLocked(deviceID(r))
	if !admin && (actor == nil || actor.Status != "approved" || !actor.Permissions["approveDevices"]) {
		fail(w, 403, "기기 승인 권한이 필요합니다.")
		return
	}
	if r.Method == "GET" {
		out := []RegisteredDevice{}
		for i := range s.cfg.RegisteredDevices {
			d := &s.cfg.RegisteredDevices[i]
			if d.Status == "pending" || d.Status == "approved" {
				out = append(out, cloneDevice(d))
			}
		}
		jsonOut(w, out)
		return
	}
	if r.Method != "PUT" && r.Method != "DELETE" {
		fail(w, 405, "PUT / DELETE required")
		return
	}
	var v struct {
		ID          string             `json:"id"`
		Status      string             `json:"status"`
		Alias       *string            `json:"alias"`
		Grants      *map[string]string `json:"grants"`
		Permissions *map[string]bool   `json:"permissions"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&v) != nil {
		fail(w, 400, "기기 설정 오류")
		return
	}
	d := s.deviceLocked(v.ID)
	if d == nil || d.Status == "draft" {
		fail(w, 404, "제출된 기기 요청 없음")
		return
	}
	if !admin && (d.ID == actor.ID || hasUserPermissions(d)) {
		fail(w, 403, "본인 또는 유저 권한이 있는 기기는 서버 PC 관리자만 관리할 수 있습니다.")
		return
	}
	if v.Permissions != nil && !admin {
		fail(w, 403, "유저 권한은 서버 PC 관리자만 부여할 수 있습니다.")
		return
	}
	if v.Alias != nil && (!admin || len(*v.Alias) > 180 || strings.IndexFunc(*v.Alias, unicode.IsControl) >= 0) {
		fail(w, 403, "별칭은 서버 PC 관리자만 180바이트 이내로 지정할 수 있습니다.")
		return
	}
	if r.Method == "DELETE" || v.Status == "blocked" {
		old := s.cfg.RegisteredDevices
		oldRecent := s.cfg.Recent
		next := []RegisteredDevice{}
		recent := []RecentEntry{}
		for _, entry := range old {
			if entry.ID != v.ID {
				next = append(next, entry)
			}
		}
		for _, entry := range oldRecent {
			if entry.Device != v.ID {
				recent = append(recent, entry)
			}
		}
		s.cfg.RegisteredDevices = next
		s.cfg.Recent = recent
		if err := s.save(); err != nil {
			s.cfg.RegisteredDevices = old
			s.cfg.Recent = oldRecent
			fail(w, 500, "기기 삭제 저장 실패")
			return
		}
		for id, session := range s.sessions {
			if !session.Admin && session.DeviceID == v.ID {
				delete(s.sessions, id)
			}
		}
		jsonOut(w, map[string]bool{"ok": true})
		return
	}
	if v.Status != "" && v.Status != "approved" {
		fail(w, 400, "지원하지 않는 승인 상태")
		return
	}
	if v.Status == "approved" && !validDeviceName(d.Name) {
		fail(w, 400, "기기 이름을 입력하여 재요청해야 합니다.")
		return
	}
	if v.Permissions != nil {
		if d.Status != "approved" {
			fail(w, 400, "승인된 기기에만 유저 권한을 부여할 수 있습니다.")
			return
		}
		for key := range *v.Permissions {
			if _, ok := permissionNames[key]; !ok {
				fail(w, 400, "알 수 없는 유저 권한")
				return
			}
		}
	}
	if !admin && v.Status == "approved" && v.Grants == nil {
		grants := d.Grants
		v.Grants = &grants
	}
	if v.Grants != nil {
		for id, access := range *v.Grants {
			found := false
			allowedPath := false
			for _, root := range s.cfg.Roots {
				if root.ID == id {
					found = true
					allowedPath = s.accessAllowed(childRequest(r, root.ID, ""), root.Path, access == "visible")
				}
			}
			if !found || (access != "visible" && access != "hidden" && access != "denied") {
				fail(w, 400, "폴더 권한 오류")
				return
			}
			if !admin && access != "denied" {
				own := actor.Grants[id]
				if !allowedPath || (own != "visible" && (own != "hidden" || access != "hidden")) {
					fail(w, 403, "본인의 폴더 접근 범위를 넘어 권한을 부여할 수 없습니다.")
					return
				}
			}
		}
	}
	if !admin && v.Grants != nil {
		merged := map[string]string{}
		for id, access := range d.Grants {
			merged[id] = access
		}
		for id, access := range *v.Grants {
			merged[id] = access
		}
		v.Grants = &merged
	}
	old := *d
	if v.Status != "" {
		d.Status = v.Status
	}
	if v.Alias != nil {
		d.Alias = strings.TrimSpace(*v.Alias)
	}
	if v.Grants != nil {
		d.Grants = *v.Grants
	}
	if v.Permissions != nil {
		d.Permissions = copyPermissions(*v.Permissions)
	}
	d.Version++
	if err := s.save(); err != nil {
		*d = old
		fail(w, 500, "기기 설정 저장 실패")
		return
	}
	jsonOut(w, map[string]bool{"ok": true})
}
func (s *Server) deviceDAV(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" && r.Method != "DELETE" {
		fail(w, 405, "POST / DELETE required")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deviceLocked(deviceID(r))
	if d == nil || d.Status != "approved" {
		fail(w, 403, "관리자 승인이 필요합니다.")
		return
	}
	old := d.DAVHash
	secret := ""
	if r.Method == "POST" {
		secret = token()
		d.DAVHash = hash(secret)
	} else {
		d.DAVHash = ""
	}
	if err := s.save(); err != nil {
		d.DAVHash = old
		fail(w, 500, "연결 정보 저장 실패")
		return
	}
	jsonOut(w, map[string]string{"username": "device-" + d.ID, "password": secret, "path": "/dav/"})
}

type deviceWriter struct {
	http.ResponseWriter
	server  *Server
	id      string
	version int
}

func (w *deviceWriter) valid() bool {
	w.server.mu.Lock()
	defer w.server.mu.Unlock()
	d := w.server.deviceLocked(w.id)
	return d != nil && d.Status == "approved" && d.Version == w.version
}
func (w *deviceWriter) Write(p []byte) (int, error) {
	if !w.valid() {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}
func (w *deviceWriter) Flush() {
	if w.valid() {
		if f, ok := w.ResponseWriter.(http.Flusher); ok {
			f.Flush()
		}
	}
}
func (w *deviceWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (s *Server) guardDevice(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	version, _ := r.Context().Value(deviceRevisionKey{}).(int)
	return &deviceWriter{w, s, deviceID(r), version}
}

// Preserve approved devices, but do not keep legacy automatic requests in the inbox.
func (s *Server) migrateDeviceRequests() bool {
	changed := false
	next := []RegisteredDevice{}
	removed := map[string]bool{}
	for _, d := range s.cfg.RegisteredDevices {
		if d.Status == "blocked" {
			changed = true
			removed[d.ID] = true
			continue
		}
		if d.Status == "pending" && (d.Name == "새 브라우저" || strings.TrimSpace(d.Name) == "") {
			d.Status = "draft"
			d.Name = ""
			d.Grants = nil
			d.Permissions = nil
			d.Version++
			changed = true
		}
		next = append(next, d)
	}
	if changed {
		s.cfg.RegisteredDevices = next
		recent := []RecentEntry{}
		for _, entry := range s.cfg.Recent {
			if !removed[entry.Device] {
				recent = append(recent, entry)
			}
		}
		s.cfg.Recent = recent
	}
	return changed
}
