package main

import (
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type indexEntry struct {
	Item  MediaItem
	Lower string
}
type indexCache struct {
	Version int
	Root    Root
	Updated time.Time
	Entries []indexEntry
}
type indexStatus struct {
	Enabled   bool      `json:"enabled"`
	DiskBytes int64     `json:"diskBytes"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Count     int       `json:"count"`
	Ready     bool      `json:"ready"`
	Building  bool      `json:"building"`
	Watching  bool      `json:"watching"`
	Updated   time.Time `json:"updated"`
	Scanned   time.Time `json:"scanned"`
	Error     string    `json:"error"`
	SaveError string    `json:"saveError"`
	Skipped   int       `json:"skipped"`
}
type rootIndex struct {
	mu      sync.RWMutex
	root    Root
	entries map[string]indexEntry
	status  indexStatus
	changes chan string
	rebuild chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
	cache   string
	exclude string
}
type IndexManager struct {
	mu     sync.Mutex
	server *Server
	roots  map[string]*rootIndex
	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	done   chan struct{}
}

func newIndexManager(s *Server) *IndexManager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &IndexManager{server: s, roots: map[string]*rootIndex{}, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
	m.syncRoots()
	go m.run()
	return m
}
func (m *IndexManager) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}
func (m *IndexManager) Close() { m.cancel(); <-m.done }
func (m *IndexManager) run() {
	defer close(m.done)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			m.mu.Lock()
			for _, x := range m.roots {
				x.cancel()
			}
			for _, x := range m.roots {
				<-x.done
			}
			m.mu.Unlock()
			return
		case <-m.wake:
			m.syncRoots()
		case <-t.C:
			m.syncRoots()
		}
	}
}
func (m *IndexManager) syncRoots() {
	m.server.mu.Lock()
	roots := append([]Root{}, m.server.cfg.Roots...)
	m.server.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, x := range m.roots {
		keep := false
		for _, r := range roots {
			if r.ID == id && r.Path == x.root.Path && !r.IndexDisabled {
				keep = true
			}
		}
		if !keep {
			x.cancel()
			<-x.done
			delete(m.roots, id)
			os.Remove(x.cache)
		}
	}
	dir, _ := filepath.Abs(filepath.Join(filepath.Dir(m.server.configPath), "search-index"))
	for _, r := range roots {
		if r.FileOnly || r.IndexDisabled || m.roots[r.ID] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(m.ctx)
		x := &rootIndex{root: r, entries: map[string]indexEntry{}, status: indexStatus{ID: r.ID, Name: r.Name, Enabled: true}, changes: make(chan string, 4096), rebuild: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{}), cache: filepath.Join(dir, r.ID+".gob"), exclude: dir}
		m.roots[r.ID] = x
		go x.run(ctx)
	}
}
func (m *IndexManager) get(id string) *rootIndex {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.roots[id]
}
func pathKey(p string) string { return strings.ToLower(filepath.ToSlash(filepath.Clean(p))) }
func within(p, base string) bool {
	p = pathKey(p)
	base = pathKey(base)
	return p == base || strings.HasPrefix(p, strings.TrimSuffix(base, "/")+"/")
}
func (x *rootIndex) requestBuild() {
	select {
	case x.rebuild <- struct{}{}:
	default:
	}
}
func (x *rootIndex) notify(p string) {
	if p != "" && within(filepath.Join(x.root.Path, p), x.exclude) {
		return
	}
	select {
	case x.changes <- p:
	default:
		x.requestBuild()
	}
}
func (x *rootIndex) snapshot() ([]indexEntry, indexStatus) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	out := make([]indexEntry, 0, len(x.entries))
	for _, e := range x.entries {
		out = append(out, e)
	}
	return out, x.status
}
func (x *rootIndex) load() {
	f, e := os.Open(x.cache)
	if e != nil {
		return
	}
	defer f.Close()
	var c indexCache
	if gob.NewDecoder(f).Decode(&c) != nil || c.Version != 1 || c.Root.ID != x.root.ID || c.Root.Path != x.root.Path {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, e := range c.Entries {
		x.entries[pathKey(e.Item.Path)] = e
	}
	x.status.Ready = true
	x.status.Count = len(x.entries)
	x.status.Updated = c.Updated
}
func (x *rootIndex) persist() {
	entries, status := x.snapshot()
	e := os.MkdirAll(filepath.Dir(x.cache), 0700)
	if e == nil {
		var f *os.File
		f, e = os.Create(x.cache + ".tmp")
		if e == nil {
			e = gob.NewEncoder(f).Encode(indexCache{1, x.root, status.Updated, entries})
			ce := f.Close()
			if e == nil {
				e = ce
			}
			if e == nil {
				e = os.Rename(x.cache+".tmp", x.cache)
			}
		}
	}
	x.mu.Lock()
	x.status.SaveError = ""
	if e != nil {
		x.status.SaveError = e.Error()
	}
	x.mu.Unlock()
}

// Never follow symlinks/junctions, including ancestors of an incremental event.
func (x *rootIndex) safe(p string) bool {
	if !within(p, x.root.Path) || within(p, x.exclude) {
		return false
	}
	for cur := p; !strings.EqualFold(filepath.Clean(cur), filepath.Clean(x.root.Path)); cur = filepath.Dir(cur) {
		st, e := os.Lstat(cur)
		if e != nil || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}
func (x *rootIndex) collect(ctx context.Context, p string) (map[string]indexEntry, int, error) {
	out := map[string]indexEntry{}
	skipped := 0
	err := filepath.WalkDir(p, func(full string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			skipped++
			if full == p {
				return e
			}
			return nil
		}
		if within(full, x.exclude) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if full == x.root.Path {
			return nil
		}
		st, e := d.Info()
		if e != nil {
			skipped++
			return nil
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			return nil
		}
		rel, e := filepath.Rel(x.root.Path, full)
		if e != nil {
			return e
		}
		k := kind(full)
		if st.IsDir() {
			k = "folder"
		}
		item := MediaItem{fileCreated(st), st.Name(), k, filepath.ToSlash(rel), x.root.ID, st.Size(), st.ModTime()}
		out[pathKey(rel)] = indexEntry{item, strings.ToLower(item.Name)}
		return nil
	})
	return out, skipped, err
}
func (x *rootIndex) build(ctx context.Context) {
	x.mu.Lock()
	x.status.Building = true
	x.mu.Unlock()
	entries, skipped, err := x.collect(ctx, x.root.Path)
	x.mu.Lock()
	defer x.mu.Unlock()
	x.status.Building = false
	if err != nil {
		x.status.Error = err.Error()
		return
	}
	x.entries = entries
	x.status.Ready = true
	x.status.Count = len(entries)
	x.status.Skipped = skipped
	x.status.Error = ""
	x.status.Scanned = time.Now()
	x.status.Updated = x.status.Scanned
}
func (x *rootIndex) update(ctx context.Context, paths map[string]bool) {
	// Drop nested events: scanning the parent already covers them.
	list := make([]string, 0, len(paths))
	for p := range paths {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) < len(list[j]) })
	done := []string{}
	for _, rel := range list {
		covered := false
		for _, d := range done {
			if within(rel, d) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		done = append(done, rel)
		full := filepath.Join(x.root.Path, filepath.FromSlash(rel))
		if !within(full, x.root.Path) || within(full, x.exclude) {
			continue
		}
		var entries map[string]indexEntry
		var err error
		if x.safe(full) {
			entries, _, err = x.collect(ctx, full)
		} else {
			_, err = os.Lstat(full)
			if err == nil {
				err = os.ErrNotExist
			}
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			x.requestBuild()
			continue
		}
		x.mu.Lock()
		for k := range x.entries {
			if within(k, rel) {
				delete(x.entries, k)
			}
		}
		for k, e := range entries {
			x.entries[k] = e
		}
		x.status.Count = len(x.entries)
		x.status.Updated = time.Now()
		x.mu.Unlock()
	}
}
func (x *rootIndex) run(ctx context.Context) {
	defer close(x.done)
	watchDone := make(chan struct{})
	initialized := make(chan struct{})
	var initOnce sync.Once
	go func() {
		defer close(watchDone)
		watchDirectory(ctx, x.root.Path, x.notify, func(ok bool) {
			x.mu.Lock()
			wasWatching := x.status.Watching
			x.status.Watching = ok
			x.mu.Unlock()
			first := false
			initOnce.Do(func() { first = true; close(initialized) })
			if ok && !first && !wasWatching {
				x.requestBuild()
			}
		})
	}()
	defer func() { <-watchDone }()
	x.load()
	select {
	case <-initialized:
	case <-ctx.Done():
		return
	}
	x.build(ctx)
	x.persist()
	dirty := true
	pending := map[string]bool{}
	tick := time.NewTicker(750 * time.Millisecond)
	defer tick.Stop()
	rescan := time.NewTicker(30 * time.Minute)
	defer rescan.Stop()
	save := time.NewTicker(30 * time.Second)
	defer save.Stop()
	for {
		select {
		case <-ctx.Done():
			if dirty {
				x.persist()
			}
			return
		case p := <-x.changes:
			if p == "" {
				x.requestBuild()
			} else {
				pending[p] = true
			}
		case <-tick.C:
			if len(pending) > 0 {
				x.update(ctx, pending)
				pending = map[string]bool{}
				dirty = true
			}
		case <-x.rebuild:
			x.build(ctx)
			dirty = true
		case <-rescan.C:
			x.build(ctx)
			dirty = true
		case <-save.C:
			if dirty {
				x.persist()
				dirty = false
			}
		}
	}
}
func (s *Server) indexAPI(w http.ResponseWriter, r *http.Request) {
	if s.index == nil {
		fail(w, 503, "색인 시작 중")
		return
	}
	if r.Method == "POST" {
		s.index.mu.Lock()
		for _, x := range s.index.roots {
			x.requestBuild()
		}
		s.index.mu.Unlock()
	} else if r.Method != "GET" {
		fail(w, 405, "지원하지 않는 메서드")
		return
	}
	out := []indexStatus{}
	s.index.mu.Lock()
	for _, x := range s.index.roots {
		x.mu.RLock()
		status := x.status
		if st, err := os.Stat(x.cache); err == nil {
			status.DiskBytes = st.Size()
		}
		out = append(out, status)
		x.mu.RUnlock()
	}
	s.index.mu.Unlock()
	s.mu.Lock()
	for _, root := range s.cfg.Roots {
		if root.IndexDisabled {
			out = append(out, indexStatus{ID: root.ID, Name: root.Name, Enabled: false})
		}
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	jsonOut(w, out)
}
func (s *Server) indexedSearch(w http.ResponseWriter, r *http.Request, q string) bool {
	if s.index == nil {
		return false
	}
	x := s.index.get(r.URL.Query().Get("root"))
	if x == nil {
		s.mu.Lock()
		disabled := false
		for _, root := range s.cfg.Roots {
			if root.ID == r.URL.Query().Get("root") {
				disabled = root.IndexDisabled
			}
		}
		s.mu.Unlock()
		if disabled {
			return false
		}
		fail(w, 503, "색인 준비 중입니다. 잠시 후 다시 검색하세요.")
		return true
	}
	entries, status := x.snapshot()
	if !status.Ready {
		fail(w, 503, "첫 파일명 색인을 만드는 중입니다. 관리 화면에서 진행 상태를 확인한 뒤 다시 검색하세요.")
		return true
	}
	stream := r.URL.Query().Get("stream") == "1"
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("X-Accel-Buffering", "no")
	}
	items := []MediaItem{}
	visited, matched := 0, 0
	flush := func(done bool) error {
		err := json.NewEncoder(w).Encode(map[string]any{"items": items, "visited": visited, "matched": matched, "skipped": status.Skipped, "done": done, "source": "index", "updating": status.Building, "updated": status.Updated, "truncated": false})
		if stream {
			items = []MediaItem{}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		return err
	}
	prefix := pathKey(r.URL.Query().Get("path"))
	if prefix == "." {
		prefix = ""
	}
	recursive := r.URL.Query().Get("recursive") != "0"
	sort.Slice(entries, func(i, j int) bool { return entries[i].Item.Path < entries[j].Item.Path })
	for _, e := range entries {
		if !s.accessAllowed(r, filepath.Join(x.root.Path, filepath.FromSlash(e.Item.Path)), true) {
			continue
		}
		if r.Context().Err() != nil {
			return true
		}
		key := pathKey(e.Item.Path)
		if prefix != "" {
			if key == prefix || !within(key, prefix) {
				continue
			}
			key = strings.TrimPrefix(key, prefix+"/")
		}
		if !recursive && strings.Contains(key, "/") {
			continue
		}
		visited++
		if strings.Contains(e.Lower, q) && matchesFileFilter(e.Item.Name, e.Item.Kind, r.URL.Query().Get("type"), r.URL.Query().Get("ext"), r.URL.Query().Get("folders") != "0") {
			items = append(items, e.Item)
			matched++
		}
		if stream && len(items) >= 100 {
			if flush(false) != nil {
				return true
			}
		}
	}
	flush(true)
	return true
}
