package diskcache

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/afero"
)

// Keep all maintenance and I/O inside the configured cache directory, even
// if a directory entry changes between enumeration and use.
type rootFS struct{ *os.Root }

func (r rootFS) Open(name string) (afero.File, error) { return r.Root.Open(name) }
func (r rootFS) OpenFile(name string, flags int, mode os.FileMode) (afero.File, error) {
	return r.Root.OpenFile(name, flags, mode)
}

// Managed serializes changes to the byte count; cache hits use only the
// existing shard locks. Each process should own a separate cache directory.
type Managed struct {
	*FileCache
	root        *os.Root
	mu          sync.Mutex
	used, limit int64
	stop, done  chan struct{}
}

// Open accounts for existing thumbnails before accepting any new writes.
func Open(dir string, maxBytes int64, maxAge time.Duration) (*Managed, error) {
	if maxBytes <= 0 || maxAge < time.Second {
		return nil, errors.New("invalid cache limits")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	c := &Managed{
		FileCache: &FileCache{fs: rootFS{root}, maxAge: maxAge},
		root:      root, limit: maxBytes,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	if err = c.sweep(context.Background(), maxBytes, ""); err != nil {
		_ = root.Close()
		return nil, err
	}
	go c.maintain()
	return c, nil
}

func (c *Managed) maintain() {
	defer close(c.done)
	tick := time.NewTicker(min(time.Hour, c.maxAge))
	defer tick.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-tick.C:
			c.mu.Lock()
			err := c.sweep(context.Background(), c.limit, "")
			c.mu.Unlock()
			if err != nil {
				log.Printf("preview cache cleanup failed: %T", err)
			}
		}
	}
}

func (c *Managed) Close() error {
	close(c.stop)
	<-c.done
	return c.root.Close()
}

// Reject links and special files, including links in either shard directory.
func (c *Managed) existing(name string) (int64, error) {
	for _, part := range []string{name[:1], filepath.Dir(name), name} {
		info, err := c.root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		if part == name {
			if info.Mode().IsRegular() {
				return info.Size(), nil
			}
			return 0, fs.ErrInvalid
		}
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return 0, fs.ErrInvalid
		}
	}
	return 0, nil
}

func (c *Managed) Load(ctx context.Context, key string) ([]byte, bool, error) {
	name, _ := c.entry(key)
	if size, err := c.existing(name); err != nil || size > c.limit {
		if errors.Is(err, fs.ErrInvalid) {
			err = nil
		}
		return nil, false, err
	}
	return c.FileCache.Load(ctx, key)
}

func (c *Managed) Store(ctx context.Context, key string, value []byte) error {
	size := int64(len(value))
	if size == 0 || size > c.limit || size > maxEntryBytes {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	name, _ := c.entry(key)
	prev, err := c.existing(name)
	if err != nil {
		return err
	}
	delta := size - prev
	if delta > c.limit-c.used {
		// Reclaim a little headroom so a full cache doesn't scan on every write.
		// Preserve the old version of this key until the atomic rename succeeds.
		target := max(prev, c.limit-c.limit/10-delta)
		if err = c.sweep(ctx, target, name); err != nil {
			return err
		}
		if delta > c.limit-c.used {
			return nil
		}
	}
	if err = c.FileCache.Store(ctx, key, value); err != nil {
		return err
	}
	c.used = max(0, c.used+delta)
	return nil
}

func (c *Managed) Delete(ctx context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	name, _ := c.entry(key)
	size, err := c.existing(name)
	if errors.Is(err, fs.ErrInvalid) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = c.FileCache.Delete(ctx, key); err != nil {
		return err
	}
	c.used = max(0, c.used-size)
	return nil
}

type candidate struct {
	name     string
	size     int64
	modified time.Time
}

// Recognize both the original afero temporary names and rand.Text names.
var tempName = regexp.MustCompile(`^\.preview-([0-9]{9}|[A-Z2-7]{26})$`)

func isHex(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789abcdef") == ""
}

// Remove only our own files. A locked file stays in the accounting, but
// doesn't prevent cleaning the remaining entries or opening the cache.
func (c *Managed) evict(name string) bool {
	mu := c.lock(filepath.Base(name))
	mu.Lock()
	defer mu.Unlock()
	err := c.root.Remove(name)
	return err == nil || errors.Is(err, fs.ErrNotExist)
}

func (c *Managed) interrupted(ctx context.Context) error {
	select {
	case <-c.stop:
		return context.Canceled
	default:
		return ctx.Err()
	}
}

func older(a, b candidate) int {
	if n := a.modified.Compare(b.modified); n != 0 {
		return n
	}
	return strings.Compare(a.name, b.name)
}

// Bound the sort buffer even when upgrading a very large, unbounded cache.
// A second pass is needed only if one batch cannot free enough space.
func (c *Managed) sweep(ctx context.Context, target int64, keep string) error {
	for {
		entries, total, err := c.scan(ctx, keep)
		if err != nil {
			return err
		}
		c.used = total
		if total <= target {
			return nil
		}
		slices.SortFunc(entries, older)
		for _, e := range entries {
			if err := c.interrupted(ctx); err != nil {
				return err
			}
			if c.evict(e.name) {
				c.used -= e.size
			}
			if c.used <= target {
				return nil
			}
		}
		if c.used == total {
			log.Print("preview cache full: unable to remove remaining files")
			return nil
		}
	}
}

// Only visit <one hex digit>/<two hex digits>/<matching 40-digit digest>.
// Unrelated files, directories and links are never eviction candidates.
func (c *Managed) scan(ctx context.Context, keep string) ([]candidate, int64, error) {
	const batch = 32768
	now := time.Now()
	var entries []candidate
	var total int64
	err := fs.WalkDir(c.root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = c.interrupted(ctx); err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		base := d.Name()
		if d.IsDir() {
			if (len(path) == 1 && isHex(base, 1)) || (len(path) == 4 && isHex(base, 2)) {
				return nil
			}
			return fs.SkipDir
		}
		if !d.Type().IsRegular() || len(path) != 5+len(base) {
			return nil
		}
		temp := tempName.MatchString(base)
		if !temp && !(isHex(base, 40) && base[:3] == path[:1]+path[2:4]) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		name := filepath.FromSlash(path)
		age := now.Sub(info.ModTime())
		if temp {
			if age >= 24*time.Hour {
				c.evict(name)
			}
			return nil
		}
		if name != keep {
			if info.Size() == 0 || info.Size() > maxEntryBytes || age >= c.maxAge {
				if c.evict(name) {
					return nil
				}
			} else {
				entries = append(entries, candidate{name, info.Size(), info.ModTime()})
				if len(entries) == 2*batch {
					slices.SortFunc(entries, older)
					entries = entries[:batch]
				}
			}
		}
		total += info.Size()
		return nil
	})
	return entries, total, err
}
