package main

import (
	"archive/zip"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
)

// Stream a ZIP without staging large media files on the server disk.
func (s *Server) folderDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		fail(w, 405, "GET required")
		return
	}
	base, err := s.resolve(r)
	if err != nil {
		fail(w, 404, "폴더가 없거나 접근할 수 없습니다.")
		return
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		fail(w, 404, "폴더를 열 수 없습니다.")
		return
	}
	defer root.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(base) + ".zip"}))
	w.Header().Set("Cache-Control", "no-store")
	z := zip.NewWriter(w)
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		// Links and junctions are not traversed, preventing cycles and aliases.
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		p := filepath.Join(base, filepath.FromSlash(name))
		current := s.withPolicy(r, r.Context().Value(adminContextKey{}) == true)
		if !s.accessAllowed(current, p, true) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		resolved, e := filepath.EvalSymlinks(p)
		if e != nil {
			return e
		}
		if !within(resolved, base) || !s.accessAllowed(current, resolved, true) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		st, e := root.Lstat(name)
		if e != nil {
			return e
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			return nil
		}
		h, e := zip.FileInfoHeader(st)
		if e != nil {
			return e
		}
		h.Name = name
		h.Method = zip.Store // Media is already compressed; avoid CPU-heavy recompression.
		if st.IsDir() {
			h.Name += "/"
			_, e = z.CreateHeader(h)
			return e
		}
		f, e := root.Open(name)
		if e != nil {
			return e
		}
		defer f.Close()
		actual, e := f.Stat()
		if e != nil {
			return e
		}
		if !actual.Mode().IsRegular() {
			return nil
		}
		entry, e := z.CreateHeader(h)
		if e != nil {
			return e
		}
		_, e = io.Copy(entry, f)
		return e
	})
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		log.Printf("폴더 ZIP 다운로드 중단: %v", err)
		// Do not finalize a truncated archive as a successful download.
		panic(http.ErrAbortHandler)
	}
}
