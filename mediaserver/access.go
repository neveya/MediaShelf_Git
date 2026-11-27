package main

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
)

type adminContextKey struct{}
type policyContextKey struct{}

type deviceGrantsKey struct{}

func (s *Server) withPolicy(r *http.Request, admin bool) *http.Request {
	s.mu.Lock()
	roots := append([]Root{}, s.cfg.Roots...)
	version := 0
	grants := map[string]string{}
	permissions := map[string]bool{}
	if d := s.deviceLocked(deviceID(r)); d != nil {
		version = d.Version
		if d.Status == "approved" {
			permissions = copyPermissions(d.Permissions)
			for id, g := range d.Grants {
				grants[id] = g
			}
		}
	}
	s.mu.Unlock()
	ctx := context.WithValue(r.Context(), adminContextKey{}, admin)
	ctx = context.WithValue(ctx, permissionsContextKey{}, permissions)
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
	grants, _ := r.Context().Value(deviceGrantsKey{}).(map[string]string)
	for _, root := range roots {
		if root.ID == r.URL.Query().Get("root") && root.FileOnly {
			if !strings.EqualFold(filepath.Clean(p), filepath.Clean(root.Path)) {
				return false
			}
			a := grants[root.ID]
			return root.Access != "denied" && (!listing || root.Access != "hidden") && (a == "visible" || a == "hidden") && (!listing || a != "hidden")
		}
	}
	for _, root := range roots {
		if root.FileOnly {
			continue
		}
		if (root.Access == "denied" || (listing && root.Access == "hidden")) && within(p, root.Path) {
			return false
		}
	}
	longest := -1
	access := "denied"
	for _, root := range roots {
		if !root.FileOnly && within(p, root.Path) && len(root.Path) > longest {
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
	return base != "" && s.accessAllowed(childRequest(r, id, path), filepath.Join(base, filepath.FromSlash(path)), listing)
}
