package main

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
)

func localPeer(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if i := strings.LastIndex(host, "%"); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}
func (s *Server) networkAllowed(r *http.Request) bool {
	s.mu.Lock()
	restricted := s.cfg.LANOnly
	s.mu.Unlock()
	if !restricted {
		return true
	}
	if !localPeer(r.RemoteAddr) {
		return false
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "True-Client-IP"} {
		if _, present := r.Header[http.CanonicalHeaderKey(name)]; present {
			return false
		}
	}
	return true
}
func (s *Server) trackConnection(c net.Conn, state http.ConnState) {
	s.connectionsMu.Lock()
	if s.connections == nil {
		s.connections = map[net.Conn]bool{}
	}
	if state == http.StateClosed || state == http.StateHijacked {
		delete(s.connections, c)
	} else {
		s.connections[c] = true
	}
	s.connectionsMu.Unlock()
}
func (s *Server) closePublicConnections() {
	s.connectionsMu.Lock()
	list := []net.Conn{}
	for c := range s.connections {
		list = append(list, c)
	}
	s.connectionsMu.Unlock()
	for _, c := range list {
		c.Close()
	}
}
func (s *Server) networkPolicy(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		s.mu.Lock()
		v := s.cfg.LANOnly
		s.mu.Unlock()
		jsonOut(w, map[string]bool{"lanOnly": v})
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var v struct {
		LANOnly *bool `json:"lanOnly"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&v) != nil || v.LANOnly == nil {
		fail(w, 400, "설정 입력 오류")
		return
	}
	s.mu.Lock()
	old := s.cfg.LANOnly
	s.cfg.LANOnly = *v.LANOnly
	if err := s.save(); err != nil {
		s.cfg.LANOnly = old
		s.mu.Unlock()
		fail(w, 500, "저장 실패")
		return
	}
	s.mu.Unlock()
	// Drop all viewing connections on enable, including local proxy streams.
	// LAN clients reconnect through the new policy. Admin listener is separate.
	if !old && *v.LANOnly {
		s.closePublicConnections()
	}
	jsonOut(w, map[string]bool{"lanOnly": *v.LANOnly})
}
