package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("timed out waiting for index")
}
func readyIndex(t *testing.T, s *Server) *rootIndex {
	t.Helper()
	s.index = newIndexManager(s)
	x := s.index.get("test")
	eventually(t, func() bool {
		x.mu.RLock()
		defer x.mu.RUnlock()
		return x.status.Ready && x.status.Watching && !x.status.Building
	})
	return x
}
func hasEntry(x *rootIndex, p string) bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	_, ok := x.entries[pathKey(p)]
	return ok
}
func TestIndexLiveChangesPersistenceAndRoots(t *testing.T) {
	s := setupMedia(t)
	x := readyIndex(t, s)
	defer func() {
		if s.index != nil {
			s.index.Close()
		}
	}()
	w := request(s, false, "GET", "/api/search?root=test&q=MATCH&stream=1", "")
	if !strings.Contains(w.Body.String(), `"source":"index"`) || !strings.Contains(w.Body.String(), "nested/Match.mp4") {
		t.Fatal(w.Body.String())
	}
	w = request(s, false, "GET", "/api/search?root=test&q=match&recursive=0", "")
	if strings.Contains(w.Body.String(), "nested/Match.mp4") {
		t.Fatal("recursive filter")
	}
	if request(s, false, "POST", "/api/index", `{}`).Code != 403 {
		t.Fatal("public index rebuild")
	}
	base := s.cfg.Roots[0].Path
	if err := os.WriteFile(filepath.Join(base, "신규.cbz"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return hasEntry(x, "신규.cbz") })
	if err := os.Rename(filepath.Join(base, "신규.cbz"), filepath.Join(base, "이름변경.cbz")); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return !hasEntry(x, "신규.cbz") && hasEntry(x, "이름변경.cbz") })
	if err := os.Remove(filepath.Join(base, "이름변경.cbz")); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return !hasEntry(x, "이름변경.cbz") })
	incoming := filepath.Join(t.TempDir(), "incoming")
	os.Mkdir(incoming, 0700)
	os.WriteFile(filepath.Join(incoming, "inside.txt"), []byte("ok"), 0600)
	if err := os.Rename(incoming, filepath.Join(base, "incoming")); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return hasEntry(x, "incoming/inside.txt") })
	if err := os.Rename(filepath.Join(base, "incoming"), filepath.Join(base, "renamed")); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return !hasEntry(x, "incoming/inside.txt") && hasEntry(x, "renamed/inside.txt") })
	if err := os.RemoveAll(filepath.Join(base, "renamed")); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return !hasEntry(x, "renamed/inside.txt") })
	s.index.Close()
	s.index = nil
	cached := &rootIndex{root: x.root, cache: x.cache, entries: map[string]indexEntry{}}
	cached.load()
	if !cached.status.Ready || !hasEntry(cached, "match.cbz") {
		t.Fatal("persistent cache missing")
	}
	os.Remove(filepath.Join(base, "match.cbz"))
	os.WriteFile(filepath.Join(base, "offline.txt"), []byte("ok"), 0600)
	x = readyIndex(t, s)
	eventually(t, func() bool { return !hasEntry(x, "match.cbz") && hasEntry(x, "offline.txt") })
	// Simulate lost notification; overflow signal must trigger a complete reconciliation.
	os.WriteFile(filepath.Join(base, "rebuild.txt"), []byte("ok"), 0600)
	x.notify("")
	eventually(t, func() bool { return hasEntry(x, "rebuild.txt") })
	w = request(s, true, "DELETE", "/api/roots", `{"id":"test"}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	eventually(t, func() bool { return s.index.get("test") == nil })
	if request(s, false, "GET", "/api/search?root=test&q=offline", "").Code != 404 {
		t.Fatal("removed root searchable")
	}
}
func TestIndexSearch60000EntriesWithoutDiskWalk(t *testing.T) {
	s := setupMedia(t)
	x := readyIndex(t, s)
	defer s.index.Close()
	runtime.GC()
	var heapBefore runtime.MemStats
	runtime.ReadMemStats(&heapBefore)
	// Synthetic metadata measures the search path independently of disk creation speed.
	x.mu.Lock()
	for i := 0; i < 60000; i++ {
		p := fmt.Sprintf("virtual/book-%05d.cbz", i)
		x.entries[pathKey(p)] = indexEntry{Item: MediaItem{Name: filepath.Base(p), Kind: "comic", Path: p, Root: "test"}, Lower: filepath.Base(p)}
	}
	before := x.status.Scanned
	x.mu.Unlock()
	runtime.GC()
	var heapAfter runtime.MemStats
	runtime.ReadMemStats(&heapAfter)
	x.persist()
	if st, err := os.Stat(x.cache); err == nil {
		t.Logf("60,000 synthetic entries: cache %.2f MiB, incremental heap %.2f MiB", float64(st.Size())/(1<<20), float64(int64(heapAfter.HeapAlloc)-int64(heapBefore.HeapAlloc))/(1<<20))
	}
	started := time.Now()
	for i := 0; i < 10; i++ {
		w := request(s, false, "GET", "/api/search?root=test&q=book-59999&folders=0", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "book-59999.cbz") {
			t.Fatal(w.Body.String())
		}
	}
	t.Logf("10 indexed searches over 60,000 synthetic entries: %s", time.Since(started))
	x.mu.RLock()
	defer x.mu.RUnlock()
	if !x.status.Scanned.Equal(before) {
		t.Fatal("search caused a rebuild")
	}
}
