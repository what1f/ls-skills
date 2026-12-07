package fetch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// CachedPage is stored on disk for offset pagination and GitHub ETag reuse.
type CachedPage struct {
	URL         string    `json:"url"`
	FinalURL    string    `json:"final_url"`
	Title       string    `json:"title"`
	Author      string    `json:"author,omitempty"`
	PublishedAt string    `json:"published_at,omitempty"`
	Source      string    `json:"source"`
	Content     string    `json:"content"`
	ETag        string    `json:"etag,omitempty"`
	CachedAt    time.Time `json:"cached_at"`
}

// PageCache manages short-lived cached pages in cacheDir/pages.
type PageCache struct {
	dir string
	ttl time.Duration
}

// NewPageCache creates a disk page cache.
func NewPageCache(cacheDir string, ttl time.Duration) *PageCache {
	return &PageCache{
		dir: filepath.Join(cacheDir, "pages"),
		ttl: ttl,
	}
}

func (c *PageCache) pathFor(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:16])+".json")
}

// Get returns a cached page if it exists and is within TTL.
func (c *PageCache) Get(key string) (*CachedPage, bool) {
	if c == nil || c.ttl <= 0 {
		return nil, false
	}
	p, ok := c.GetStale(key)
	if !ok {
		return nil, false
	}
	if time.Since(p.CachedAt) > c.ttl {
		return nil, false
	}
	return p, true
}

// GetStale returns a cached page regardless of TTL (used for ETag 304 revalidation).
func (c *PageCache) GetStale(key string) (*CachedPage, bool) {
	if c == nil {
		return nil, false
	}
	data, err := os.ReadFile(c.pathFor(key))
	if err != nil {
		return nil, false
	}
	var page CachedPage
	if err := json.Unmarshal(data, &page); err != nil || page.Content == "" {
		return nil, false
	}
	return &page, true
}

// Put writes page atomically to disk.
func (c *PageCache) Put(key string, page *CachedPage) {
	if c == nil || c.ttl <= 0 || page == nil || page.Content == "" {
		return
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	cp := *page
	cp.CachedAt = time.Now().UTC()
	data, err := json.Marshal(&cp)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(c.dir, ".page-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	_ = os.Rename(tmpName, c.pathFor(key))
}
