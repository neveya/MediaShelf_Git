package main

import (
	"encoding/xml"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type davMulti struct {
	XMLName   xml.Name      `xml:"DAV: multistatus"`
	Responses []davResponse `xml:"DAV: response"`
}
type davResponse struct {
	Href     string      `xml:"DAV: href"`
	Propstat davPropstat `xml:"DAV: propstat"`
}
type davPropstat struct {
	Prop   davProp `xml:"DAV: prop"`
	Status string  `xml:"DAV: status"`
}
type davProp struct {
	Name        string  `xml:"DAV: displayname"`
	Type        davType `xml:"DAV: resourcetype"`
	Length      string  `xml:"DAV: getcontentlength,omitempty"`
	Modified    string  `xml:"DAV: getlastmodified,omitempty"`
	ContentType string  `xml:"DAV: getcontenttype,omitempty"`
	ETag        string  `xml:"DAV: getetag,omitempty"`
}
type davType struct {
	Collection *struct{} `xml:"DAV: collection,omitempty"`
}

func davItem(path, name string, dir bool, size int64, modified time.Time) davResponse {
	u := url.URL{Path: path}
	p := davProp{Name: name}
	if dir {
		p.Type.Collection = &struct{}{}
		p.ContentType = "httpd/unix-directory"
	} else {
		p.Length = strconv.FormatInt(size, 10)
		p.ContentType = "application/octet-stream"
		p.ETag = fmt.Sprintf(`"%x-%x"`, size, modified.UnixNano())
	}
	if !modified.IsZero() {
		p.Modified = modified.UTC().Format(http.TimeFormat)
	}
	return davResponse{u.EscapedPath(), davPropstat{p, "HTTP/1.1 200 OK"}}
}
func (s *Server) dav(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("DAV", "1")
	w.Header().Set("Allow", "OPTIONS, PROPFIND, GET, HEAD")
	if o := r.Header.Get("Origin"); o != "" {
		u, e := url.Parse(o)
		if e != nil || u.Host != r.Host {
			fail(w, 403, "다른 출처는 허용하지 않습니다.")
			return
		}
	}
	user, password, ok := r.BasicAuth()
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="MediaShelf", charset="UTF-8"`)
		fail(w, 401, "승인된 브라우저에서 발급한 기기별 WebDAV 연결 정보를 사용하세요.")
		return
	}
	ip := ipOf(r)
	s.mu.Lock()
	a := s.attempts["dav:"+ip]
	if time.Since(a.Since) > time.Minute {
		a = Attempt{Since: time.Now()}
	}
	registeredID := strings.TrimPrefix(user, "device-")
	device := s.deviceLocked(registeredID)
	expected := ""
	if strings.HasPrefix(user, "device-") && device != nil && device.Status == "approved" {
		expected = device.DAVHash
	}
	if a.Count >= 10 {
		s.mu.Unlock()
		fail(w, 429, "잠시 후 다시 시도하세요.")
		return
	}
	valid := expected != "" && verifyPassword(password, expected)
	if !valid {
		a.Count++
		s.attempts["dav:"+ip] = a
		s.mu.Unlock()
		w.Header().Set("WWW-Authenticate", `Basic realm="MediaShelf", charset="UTF-8"`)
		fail(w, 401, "인증 실패")
		return
	}
	delete(s.attempts, "dav:"+ip)
	sid := "dav-" + hash(registeredID + "\n" + ip + "\n" + r.UserAgent())[:24]
	s.sessions[sid] = &Session{ID: sid, DeviceID: registeredID, IP: ip, UA: r.UserAgent(), Protocol: "WebDAV", Device: "WebDAV 클라이언트", Seen: time.Now(), Expires: time.Now().Add(24 * time.Hour)}
	s.mu.Unlock()
	if s.isPaused() {
		w.Header().Set("Retry-After", "60")
		fail(w, 503, "파일 제공이 일시 중지되었습니다.")
		return
	}
	r = s.withPolicy(withDevice(r, registeredID), false)
	w = s.guardDevice(&pauseWriter{w, s}, r)
	if r.Method == "OPTIONS" {
		w.WriteHeader(204)
		return
	}
	if r.Method != "PROPFIND" && r.Method != "GET" && r.Method != "HEAD" {
		fail(w, 405, "읽기 전용 WebDAV입니다.")
		return
	}
	r = s.withPolicy(r, false)
	tail := strings.TrimPrefix(r.URL.Path, "/dav")
	parts := strings.Split(strings.Trim(tail, "/"), "/")
	root, rel := "", ""
	if len(parts) > 0 {
		root = parts[0]
	}
	if len(parts) > 1 {
		rel = strings.Join(parts[1:], "/")
	}
	for _, part := range parts {
		if part == ".." || part == "." || strings.ContainsAny(part, `\:`) {
			fail(w, 403, "경로 오류")
			return
		}
	}
	s.mu.Lock()
	roots := append([]Root{}, s.cfg.Roots...)
	s.mu.Unlock()
	entries := []davResponse{}
	if root == "" {
		if r.Method != "PROPFIND" {
			fail(w, 405, "폴더는 WebDAV 목록으로 탐색하세요.")
			return
		}
		entries = append(entries, davItem("/dav/", "MediaShelf", true, 0, time.Time{}))
		if r.Header.Get("Depth") != "0" {
			for _, rt := range roots {
				if !s.referenceAllowed(r, rt.ID, "", true) {
					continue
				}
				if rt.FileOnly {
					if st, e := os.Stat(rt.Path); e == nil && st.Mode().IsRegular() {
						entries = append(entries, davItem("/dav/"+rt.ID+"/", rt.Name, false, st.Size(), st.ModTime()))
					}
				} else {
					entries = append(entries, davItem("/dav/"+rt.ID+"/", rt.Name, true, 0, time.Time{}))
				}
			}
		}
	} else {
		p, e := s.resolve(childRequest(r, root, rel))
		if e != nil {
			fail(w, 404, "공유 폴더 또는 파일 없음")
			return
		}
		st, e := os.Stat(p)
		if e != nil {
			fail(w, 404, "파일 없음")
			return
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			fail(w, 404, "일반 파일만 접근할 수 있습니다.")
			return
		}
		if r.Method == "GET" || r.Method == "HEAD" {
			if st.IsDir() {
				fail(w, 405, "PROPFIND를 사용하세요.")
				return
			}
			f, e := os.Open(p)
			if e != nil {
				fail(w, 404, "파일 없음")
				return
			}
			defer f.Close()
			if kind(p) != "image" && kind(p) != "video" {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": st.Name()}))
			}
			if r.Method == "GET" {
				s.recordRecent(r, root, rel)
			}
			http.ServeContent(w, r, st.Name(), st.ModTime(), f)
			return
		}
		href := "/dav/" + root + "/" + rel
		if st.IsDir() && !strings.HasSuffix(href, "/") {
			href += "/"
		}
		name := st.Name()
		if rel == "" {
			for _, rt := range roots {
				if rt.ID == root {
					name = rt.Name
				}
			}
		}
		entries = append(entries, davItem(href, name, st.IsDir(), st.Size(), st.ModTime()))
		if st.IsDir() && r.Header.Get("Depth") != "0" {
			files, e := os.ReadDir(p)
			if e != nil {
				fail(w, 403, "폴더 읽기 실패")
				return
			}
			for _, f := range files {
				child := filepath.ToSlash(filepath.Join(rel, f.Name()))
				cp, e := s.resolve(childRequest(r, root, child))
				if e != nil || !s.accessAllowed(r, cp, true) {
					continue
				}
				info, e := os.Stat(cp)
				if e != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
					continue
				}
				link := "/dav/" + root + "/" + child
				if info.IsDir() {
					link += "/"
				}
				entries = append(entries, davItem(link, f.Name(), info.IsDir(), info.Size(), info.ModTime()))
			}
		}
	}
	depth := r.Header.Get("Depth")
	if depth != "0" && depth != "1" {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(403)
		w.Write([]byte(`<D:error xmlns:D="DAV:"><D:propfind-finite-depth/></D:error>`))
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(207)
	w.Write([]byte(xml.Header))
	xml.NewEncoder(w).Encode(davMulti{Responses: entries})
}
