package pkgcache

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type upstream struct {
	hits     atomic.Int32
	conds    atomic.Int32
	down     atomic.Bool
	truncate atomic.Bool
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.hits.Add(1)
	if u.down.Load() {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	modified := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if since, err := http.ParseTime(r.Header.Get("If-Modified-Since")); err == nil && !modified.After(since) {
		u.conds.Add(1)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Last-Modified", modified.Format(http.TimeFormat))
	if u.truncate.Load() {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, "partial")
		return
	}
	io.WriteString(w, "content of "+r.URL.Path)
}

func setup(t *testing.T) (*upstream, *httptest.Server, *Cache) {
	up := &upstream{}
	upSrv := httptest.NewServer(up)
	t.Cleanup(upSrv.Close)
	cache := New(t.TempDir(), upSrv.URL, Pacman)
	mux := http.NewServeMux()
	mux.Handle("GET /mirror/{path...}", cache)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return up, srv, cache
}

func fetch(t *testing.T, srv *httptest.Server, p string) (int, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + "/mirror/" + p)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestPackageFetchedOnce(t *testing.T) {
	up, srv, _ := setup(t)
	const pkg = "core/os/x86_64/bash-5.3-1-x86_64.pkg.tar.zst"
	for range 2 {
		if code, body := fetch(t, srv, pkg); code != 200 || body != "content of /"+pkg {
			t.Fatalf("got %d %q", code, body)
		}
	}
	if n := up.hits.Load(); n != 1 {
		t.Fatalf("upstream hit %d times, want 1", n)
	}
}

func TestTruncatedPackageNotCached(t *testing.T) {
	up, srv, _ := setup(t)
	const pkg = "core/os/x86_64/glibc-2.42-1-x86_64.pkg.tar.zst"
	up.truncate.Store(true)
	fetch(t, srv, pkg)
	up.truncate.Store(false)
	if code, body := fetch(t, srv, pkg); code != 200 || body != "content of /"+pkg {
		t.Fatalf("got %d %q", code, body)
	}
	if n := up.hits.Load(); n != 2 {
		t.Fatalf("upstream hit %d times, want 2", n)
	}
}

func TestIndexRevalidatedAndServedStale(t *testing.T) {
	up, srv, cache := setup(t)
	const db = "core/os/x86_64/core.db"
	fetch(t, srv, db)
	fetch(t, srv, db)
	if n := up.hits.Load(); n != 1 {
		t.Fatalf("fresh index refetched: %d upstream hits", n)
	}

	cache.checked[db] = time.Time{}
	if code, _ := fetch(t, srv, db); code != 200 || up.conds.Load() != 1 {
		t.Fatalf("got %d with %d conditional hits, want a 304 revalidation", code, up.conds.Load())
	}

	cache.checked[db] = time.Time{}
	up.down.Store(true)
	if code, body := fetch(t, srv, db); code != 200 || body != "content of /"+db {
		t.Fatalf("stale index not served: %d %q", code, body)
	}
}

func TestUnknownFilesRefused(t *testing.T) {
	up, srv, _ := setup(t)
	for _, p := range []string{"core/os/x86_64/index.html", "../../etc/passwd", ""} {
		if code, _ := fetch(t, srv, p); code != 404 {
			t.Errorf("%q: got %d, want 404", p, code)
		}
	}
	if n := up.hits.Load(); n != 0 {
		t.Fatalf("upstream hit %d times, want 0", n)
	}
}
