package main

import "net/http"

type permissionsContextKey struct{}

var permissionNames = map[string]string{"renameRoots": "공유 폴더명 수정", "favorites": "폴더 및 즐겨찾기 관리", "approveDevices": "기기 승인 및 폴더 접근 권한", "sessions": "접속 관리 (관리자 제외)", "editNotes": "공유 메모 편집"}

func localAdmin(r *http.Request) bool { v, _ := r.Context().Value(adminContextKey{}).(bool); return v }
func can(r *http.Request, key string) bool {
	if localAdmin(r) {
		return true
	}
	p, _ := r.Context().Value(permissionsContextKey{}).(map[string]bool)
	return p[key]
}
func copyPermissions(p map[string]bool) map[string]bool {
	v := map[string]bool{}
	for k, b := range p {
		if _, ok := permissionNames[k]; ok && b {
			v[k] = true
		}
	}
	return v
}
func hasUserPermissions(d *RegisteredDevice) bool {
	for _, v := range d.Permissions {
		if v {
			return true
		}
	}
	return false
}
