// Package liveimage keeps a local copy of the official Arch Linux netboot files that unprovisioned hosts boot into.
package liveimage

import (
	"bufio"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	Kernel    = "arch/boot/x86_64/vmlinuz-linux"
	Initramfs = "arch/boot/x86_64/initramfs-linux.img"
	rootfs    = "arch/x86_64/airootfs.sfs"
	rootfsSum = "arch/x86_64/airootfs.sha512"
	completed = ".complete"
)

// The initramfs checks rootfs against its CMS signature itself when booted with cms_verify=y.
var releaseFiles = []string{Kernel, Initramfs, rootfs, rootfs + ".cms.sig", rootfsSum}

var releasePattern = regexp.MustCompile(`archlinux-(\d{4}\.\d{2}\.\d{2})-x86_64\.iso`)

type Cache struct {
	dir    string
	mirror string
	client *http.Client

	mu    sync.RWMutex
	ready string
}

// New returns a cache in dir that downloads from mirror, the URL of an Arch mirror's iso/ directory.
func New(dir, mirror string) *Cache {
	return &Cache{dir: dir, mirror: strings.TrimSuffix(mirror, "/"), client: http.DefaultClient}
}

// Ready reports the release hosts can boot, if any.
func (c *Cache) Ready() (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ready, c.ready != ""
}

// Sync makes release ("latest" or a date such as 2026.12.01) available locally.
// When the mirror is unreachable, the newest complete local release is used instead.
func (c *Cache) Sync(ctx context.Context, release string) error {
	if release == "latest" {
		resolved, err := c.latest(ctx)
		if err != nil {
			if local := c.newestLocal(); local != "" {
				slog.Warn("cannot resolve latest Arch release, using local copy", "release", local, "err", err)
				c.setReady(local)
				return nil
			}
			return err
		}
		release = resolved
	}
	if !c.complete(release) {
		slog.Info("downloading Arch live image", "release", release)
		if err := c.download(ctx, release); err != nil {
			return err
		}
	}
	c.setReady(release)
	slog.Info("Arch live image ready", "release", release)
	return nil
}

func (c *Cache) setReady(release string) {
	c.mu.Lock()
	c.ready = release
	c.mu.Unlock()
}

func (c *Cache) latest(ctx context.Context) (string, error) {
	body, err := c.get(ctx, c.mirror+"/latest/sha256sums.txt")
	if err != nil {
		return "", err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, 1<<16))
	if err != nil {
		return "", err
	}
	m := releasePattern.FindSubmatch(b)
	if m == nil {
		return "", errors.New("no release listed in latest/sha256sums.txt")
	}
	return string(m[1]), nil
}

func (c *Cache) complete(release string) bool {
	_, err := os.Stat(filepath.Join(c.dir, release, completed))
	return err == nil
}

func (c *Cache) newestLocal() string {
	entries, _ := os.ReadDir(c.dir)
	var releases []string
	for _, e := range entries {
		if e.IsDir() && c.complete(e.Name()) {
			releases = append(releases, e.Name())
		}
	}
	if len(releases) == 0 {
		return ""
	}
	return slices.Max(releases)
}

func (c *Cache) download(ctx context.Context, release string) error {
	dir := filepath.Join(c.dir, release)
	for _, name := range releaseFiles {
		if err := c.fetch(ctx, c.mirror+"/"+release+"/"+name, filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("download %s: %w", name, err)
		}
	}
	if err := verifySHA512(filepath.Join(dir, rootfs), filepath.Join(dir, rootfsSum)); err != nil {
		os.Remove(filepath.Join(dir, rootfs))
		return err
	}
	return os.WriteFile(filepath.Join(dir, completed), nil, 0o644)
}

func (c *Cache) fetch(ctx context.Context, url, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	body, err := c.get(ctx, url)
	if err != nil {
		return err
	}
	defer body.Close()

	part := dest + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		os.Remove(part)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(part)
		return err
	}
	return os.Rename(part, dest)
}

func (c *Cache) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return resp.Body, nil
}

func verifySHA512(file, sumFile string) error {
	sums, err := os.Open(sumFile)
	if err != nil {
		return err
	}
	defer sums.Close()
	var want string
	s := bufio.NewScanner(sums)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 2 && path.Base(fields[1]) == filepath.Base(file) {
			want = fields[0]
		}
	}
	if want == "" {
		return fmt.Errorf("%s lists no checksum for %s", sumFile, filepath.Base(file))
	}

	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha512.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s: sha512 mismatch", filepath.Base(file))
	}
	return nil
}

// ServeHTTP serves files of complete releases at /{release}/{path...}.
func (c *Cache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	release, name := r.PathValue("release"), r.PathValue("path")
	if !releaseDir.MatchString(release) || !c.complete(release) {
		http.NotFound(w, r)
		return
	}
	http.ServeFileFS(w, r, os.DirFS(filepath.Join(c.dir, release)), name)
}

var releaseDir = regexp.MustCompile(`^\d{4}\.\d{2}\.\d{2}$`)
