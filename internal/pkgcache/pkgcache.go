// Package pkgcache is a caching mirror for OS package repositories. Package files never change
// once published, so they are cached forever; repo indexes change, so they are revalidated.
package pkgcache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Rules classify a repository's files by name, as path.Match patterns. Files matching
// neither list are not served.
type Rules struct {
	Immutable []string
	Mutable   []string
}

var Pacman = Rules{
	Immutable: []string{"*.pkg.tar.*"},
	Mutable:   []string{"*.db", "*.db.sig", "*.files", "*.files.sig"},
}

// How long a revalidated index is served before upstream is asked again.
const indexMaxAge = time.Minute

var errNotFound = errors.New("not found upstream")

type Cache struct {
	dir      string
	upstream string
	rules    Rules
	client   *http.Client
	locks    keyedMutex

	mu      sync.Mutex
	checked map[string]time.Time
}

// New returns a cache in dir for the repository mirrored at upstream.
func New(dir, upstream string, rules Rules) *Cache {
	return &Cache{
		dir:      dir,
		upstream: strings.TrimSuffix(upstream, "/"),
		rules:    rules,
		client:   http.DefaultClient,
		locks:    keyedMutex{locks: map[string]*refMutex{}},
		checked:  map[string]time.Time{},
	}
}

// ServeHTTP serves the repository file at {path...}.
func (c *Cache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := path.Clean("/" + r.PathValue("path"))[1:]
	local := filepath.Join(c.dir, filepath.FromSlash(name))
	switch base := path.Base(name); {
	case matchAny(c.rules.Immutable, base):
		c.serveImmutable(w, r, name, local)
	case matchAny(c.rules.Mutable, base):
		c.serveMutable(w, r, name, local)
	default:
		http.NotFound(w, r)
	}
}

func (c *Cache) serveImmutable(w http.ResponseWriter, r *http.Request, name, local string) {
	unlock := c.locks.lock(name)
	if _, err := os.Stat(local); err == nil {
		unlock()
		http.ServeFile(w, r, local)
		return
	}
	defer unlock()

	resp, err := c.get(context.WithoutCancel(r.Context()), name, time.Time{})
	if err != nil {
		upstreamError(w, r, name, err)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	if resp.ContentLength >= 0 {
		w.Header().Set("Content-Length", fmt.Sprint(resp.ContentLength))
	}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		w.Header().Set("Last-Modified", lm)
	}
	// The download continues into the cache even if this client goes away.
	client := &bestEffortWriter{w: w}
	if err := store(io.TeeReader(resp.Body, client), resp, local); err != nil {
		slog.Error("cache package file", "path", name, "err", err)
	}
}

func (c *Cache) serveMutable(w http.ResponseWriter, r *http.Request, name, local string) {
	unlock := c.locks.lock(name)
	err := c.revalidate(r.Context(), name, local)
	unlock()
	if err != nil {
		if _, statErr := os.Stat(local); statErr != nil || errors.Is(err, errNotFound) {
			upstreamError(w, r, name, err)
			return
		}
		slog.Warn("upstream unavailable, serving cached index", "path", name, "err", err)
	}
	http.ServeFile(w, r, local)
}

func (c *Cache) revalidate(ctx context.Context, name, local string) error {
	c.mu.Lock()
	fresh := time.Since(c.checked[name]) < indexMaxAge
	c.mu.Unlock()
	if fresh {
		if _, err := os.Stat(local); err != nil {
			return errNotFound
		}
		return nil
	}

	var since time.Time
	if fi, err := os.Stat(local); err == nil {
		since = fi.ModTime()
	}
	resp, err := c.get(ctx, name, since)
	if errors.Is(err, errNotFound) {
		os.Remove(local)
		c.markChecked(name)
		return err
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		if err := store(resp.Body, resp, local); err != nil {
			return err
		}
	}
	c.markChecked(name)
	return nil
}

func (c *Cache) markChecked(name string) {
	c.mu.Lock()
	c.checked[name] = time.Now()
	c.mu.Unlock()
}

// get requests name upstream. A non-zero since makes the request conditional, and a
// 304 response is returned as-is.
func (c *Cache) get(ctx context.Context, name string, since time.Time) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.upstream+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	if !since.IsZero() {
		req.Header.Set("If-Modified-Since", since.UTC().Format(http.TimeFormat))
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNotModified:
		return resp, nil
	case http.StatusNotFound:
		resp.Body.Close()
		return nil, errNotFound
	default:
		resp.Body.Close()
		return nil, fmt.Errorf("upstream %s: %s", name, resp.Status)
	}
}

// store writes body to local atomically, rejecting a body shorter or longer than announced.
func store(body io.Reader, resp *http.Response, local string) error {
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return err
	}
	part := local + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, body)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
		err = fmt.Errorf("got %d of %d bytes", n, resp.ContentLength)
	}
	if err != nil {
		os.Remove(part)
		return err
	}
	if modified, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		os.Chtimes(part, modified, modified)
	}
	return os.Rename(part, local)
}

func upstreamError(w http.ResponseWriter, r *http.Request, name string, err error) {
	if errors.Is(err, errNotFound) {
		http.NotFound(w, r)
		return
	}
	slog.Error("fetch from upstream", "path", name, "err", err)
	http.Error(w, "upstream unavailable", http.StatusBadGateway)
}

func matchAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

type bestEffortWriter struct {
	w      io.Writer
	failed bool
}

func (b *bestEffortWriter) Write(p []byte) (int, error) {
	if !b.failed {
		if _, err := b.w.Write(p); err != nil {
			b.failed = true
		}
	}
	return len(p), nil
}

type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*refMutex
}

type refMutex struct {
	sync.Mutex
	refs int
}

func (k *keyedMutex) lock(key string) (unlock func()) {
	k.mu.Lock()
	l := k.locks[key]
	if l == nil {
		l = &refMutex{}
		k.locks[key] = l
	}
	l.refs++
	k.mu.Unlock()

	l.Lock()
	return func() {
		l.Unlock()
		k.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(k.locks, key)
		}
		k.mu.Unlock()
	}
}
