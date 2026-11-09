package main

import (
	"context"
	"net/http"
	"path/filepath"
)

type adminContextKey struct{}
type policyContextKey struct{}

type deviceGrantsKey struct{}

func (s *Server) withPolicy(r *http.Request, admin bool) *http.Request {
	s.mu.Lock()
	roots := append([]Root{}, s.cfg.Roots...)
	version := 0
	grants := map[string]string{}
	if d := s.deviceLocked(deviceID(r)); d != nil {
		version = d.Version
		if d.Status == "approved" {
			for id, g := range d.Grants {
				grants[id] = g
			}
		}
	}
	s.mu.Unlock()
	ctx := context.WithValue(r.Context(), adminContextKey{}, admin)
	ctx = context.WithValue(ctx, deviceRevisionKey{}, version)
	ctx = context.WithValue(ctx, deviceGrantsKey{}, grants)
	ctx = context.WithValue(ctx, policyContextKey{}, roots)
	return r.WithContext(ctx)
}
func childRequest(r *http.Request, root, path string) *http.Request {
	return requestPath(root, path).WithContext(r.Context())
}
func (s *Server) accessAllowed(r *http.Request, p string, listing bool) bool {
	if admin, ok := r.Context().Value(adminContextKey{}).(bool); ok && admin {
		return true
	}
	roots, ok := r.Context().Value(policyContextKey{}).([]Root)
	if !ok {
		r = s.withPolicy(r, false)
		roots, _ = r.Context().Value(policyContextKey{}).([]Root)
	}
	for _, root := range roots {
		if (root.Access == "denied" || (listing && root.Access == "hidden")) && within(p, root.Path) {
			return false
		}
	}
	grants, _ := r.Context().Value(deviceGrantsKey{}).(map[string]string)
	longest := -1
	access := "denied"
	for _, root := range roots {
		if within(p, root.Path) && len(root.Path) > longest {
			longest = len(root.Path)
			access = grants[root.ID]
		}
	}
	return (access == "visible" || access == "hidden") && (!listing || access != "hidden")
}
func (s *Server) referenceAllowed(r *http.Request, id, path string, listing bool) bool {
	s.mu.Lock()
	base := ""
	for _, root := range s.cfg.Roots {
		if root.ID == id {
			base = root.Path
			break
		}
	}
	s.mu.Unlock()
	return base != "" && s.accessAllowed(r, filepath.Join(base, filepath.FromSlash(path)), listing)
}
