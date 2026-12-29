// Package deps implements the initiator's per-project download service.
// Downloaded bytes are opaque on the host. Only the project sandbox unpacks them.
package deps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxFile     = 64 << 20
	maxCache    = 512 << 20
	maxRequests = 1024
)

type Cache struct {
	dir                       string
	offline, refresh          bool
	client                    *http.Client
	slots                     chan struct{}
	commit                    sync.Mutex
	requests, hits, downloads atomic.Int64
}

func Open(dir string, offline, refresh bool) (*Cache, error) {
	if offline && refresh {
		return nil, errors.New("choose only one of -offline and -refresh")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &Cache{dir: dir, offline: offline, refresh: refresh, slots: make(chan struct{}, 4),
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			DialContext: publicDial, MaxResponseHeaderBytes: 64 << 10, DisableCompression: true,
			IdleConnTimeout: 15 * time.Second,
		}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Cache) Close() {
	c.client.CloseIdleConnections()
	if c.requests.Load() > 0 {
		fmt.Fprintf(os.Stderr, "Dependencies: %d downloaded, %d cache hits\n", c.downloads.Load(), c.hits.Load())
	}
}

// No proxy, redirects, credentials or second DNS resolution at dial time.
func publicDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			continue
		}
		conn, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return conn, nil
		}
		err = e
	}
	if err == nil {
		err = errors.New("no public address")
	}
	return nil, err
}

var sources = regexp.MustCompile(`^https://(index\.crates\.io/([a-z0-9_-]{1,2}/){1,2}[a-z0-9_-]+|static\.crates\.io/crates/[A-Za-z0-9_-]+/[A-Za-z0-9_+.-]+\.crate|codeload\.github\.com/[\w.-]+/[\w.-]+/(tar\.gz|zip)/[\w./+-]+|gitlab\.com/[\w./-]+/-/archive/[\w./+-]+)$`)

func allowed(raw string) bool {
	return len(raw) <= 1024 && sources.MatchString(raw) && !strings.Contains(raw, "/../") && !strings.Contains(raw, "/./")
}

func (c *Cache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw := r.Header.Get("Chicken-URL")
	if r.Method != "GET" || r.URL.Path != "/deps" || !allowed(raw) {
		http.Error(w, "unsupported dependency URL", http.StatusForbidden)
		return
	}
	if c.requests.Add(1) > maxRequests {
		http.Error(w, "dependency request budget exhausted", 429)
		return
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-r.Context().Done():
		return
	}
	file, status, err := c.get(r.Context(), raw)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	defer file.Close()
	_, _ = io.Copy(w, file)
}

func verified(path string, mutable bool) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile+sha256.Size ||
		(mutable && time.Since(info.ModTime()) > 6*time.Hour) {
		f.Close()
		return nil, errors.New("unusable or expired entry")
	}
	var want [sha256.Size]byte
	_, err = io.ReadFull(f, want[:])
	h := sha256.New()
	if err == nil {
		_, err = io.Copy(h, f)
	}
	if err != nil || want != [sha256.Size]byte(h.Sum(nil)) {
		f.Close()
		return nil, errors.New("invalid cache checksum")
	}
	if _, err = f.Seek(sha256.Size, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (c *Cache) get(ctx context.Context, raw string) (*os.File, int, error) {
	key := sha256.Sum256([]byte(raw))
	path := filepath.Join(c.dir, hex.EncodeToString(key[:]))
	if !c.refresh {
		f, err := verified(path, !c.offline && strings.HasPrefix(raw, "https://index.crates.io/"))
		if err == nil {
			c.hits.Add(1)
			return f, 200, nil
		}
	}
	if c.offline {
		return nil, 503, fmt.Errorf("offline cache miss for %s", raw)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, 400, errors.New("invalid dependency URL")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 502, fmt.Errorf("dependency download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		code := 502
		if resp.StatusCode == 404 {
			code = 404
		}
		return nil, code, fmt.Errorf("upstream returned HTTP %d for %s", resp.StatusCode, raw)
	}
	if resp.ContentLength > maxFile {
		return nil, 413, errors.New("dependency exceeds 64 MiB")
	}
	f, err := os.CreateTemp(c.dir, ".incoming-")
	if err != nil {
		return nil, 500, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	if _, err = f.Seek(sha256.Size, io.SeekStart); err != nil {
		return nil, 500, err
	}
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxFile+1))
	if err != nil || n <= 0 || n > maxFile {
		return nil, 502, errors.New("incomplete or oversized dependency")
	}
	if _, err = f.WriteAt(h.Sum(nil), 0); err != nil {
		return nil, 500, err
	}
	if err = f.Close(); err != nil {
		return nil, 500, err
	}
	c.commit.Lock()
	defer c.commit.Unlock()
	if err = os.Rename(f.Name(), path); err != nil {
		return nil, 500, err
	}
	c.downloads.Add(1)
	if err = c.trim(path); err != nil {
		return nil, 500, err
	}
	data, err := verified(path, false)
	if err != nil {
		return nil, 500, err
	}
	return data, 200, nil
}

// Keep the newest downloads. Ignore unrelated files and unfinished writes.
func (c *Cache) trim(keep string) error {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	var files []os.FileInfo
	var total int64
	for _, e := range entries {
		if len(e.Name()) != 64 || !e.Type().IsRegular() {
			continue
		}
		if _, err := hex.DecodeString(e.Name()); err != nil {
			continue
		}
		info, err := e.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		total += info.Size()
		if e.Name() != filepath.Base(keep) {
			files = append(files, info)
		}
	}
	if total <= maxCache {
		return nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, f := range files {
		if total <= maxCache {
			break
		}
		if err := os.Remove(filepath.Join(c.dir, f.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		total -= f.Size()
	}
	return nil
}
