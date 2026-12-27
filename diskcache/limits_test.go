package diskcache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
)

func TestPreviewCacheLimits(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	cache, err := Open(dir, 10, time.Hour)
	require.NoError(t, err)
	defer cache.Close()
	put := func(k, v string) { t.Helper(); require.NoError(t, cache.Store(ctx, k, []byte(v))) }
	check := func(k, want string) {
		t.Helper()
		data, found, err := cache.Load(ctx, k)
		require.NoError(t, err)
		require.Equal(t, want != "", found, k)
		require.Equal(t, want, string(data), k)
	}
	put("a", "aaaa")
	put("b", "bbbbbb")
	check("a", "aaaa")
	// Make the oldest key deterministic on disks with coarse timestamps.
	name, _ := cache.entry("a")
	past := time.Now().Add(-time.Minute)
	require.NoError(t, os.Chtimes(filepath.Join(dir, name), past, past))
	put("b", "12345678901")
	check("b", "bbbbbb")
	put("c", "ccc")
	check("a", "")
	check("b", "bbbbbb")
	check("c", "ccc")
	put("b", "b")
	put("d", "dddddd")
	check("b", "b")
	check("c", "ccc")
	require.NoError(t, cache.Delete(ctx, "d"))
	put("e", "eeeeee")
	check("c", "ccc")
	check("e", "eeeeee")
}

func TestPreviewCacheStartupCleanup(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	old := New(afero.NewOsFs(), dir)
	seed := func(key string, age time.Duration) string {
		t.Helper()
		require.NoError(t, old.Store(ctx, key, []byte("1234")))
		name, _ := old.entry(key)
		path := filepath.Join(dir, name)
		ts := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(path, ts, ts))
		return path
	}
	oldest := seed("expired", 48*time.Hour)
	first := seed("first", 30*time.Minute)
	last := seed("last", time.Minute)
	shard := filepath.Dir(last)
	stale := filepath.Join(shard, ".preview-123456789")
	staleNew := filepath.Join(shard, ".preview-ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	keep := []string{filepath.Join(dir, "notes.txt"), filepath.Join(shard, ".preview-notes"), filepath.Join(shard, ".preview-123456788"), filepath.Join(dir, "other", filepath.Base(last)), filepath.Join(filepath.Dir(first), filepath.Base(last))}
	for _, name := range append(keep, stale, staleNew) {
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0700))
		require.NoError(t, os.WriteFile(name, []byte("test"), 0600))
		if filepath.Base(name) != ".preview-123456788" {
			ts := time.Now().Add(-48 * time.Hour)
			require.NoError(t, os.Chtimes(name, ts, ts))
		}
	}
	cache, err := Open(dir, 5, time.Hour)
	require.NoError(t, err)
	defer cache.Close()
	for _, name := range []string{oldest, first, stale, staleNew} {
		require.NoFileExists(t, name)
	}
	for _, name := range append(keep, last) {
		require.FileExists(t, name)
	}
}

func TestPreviewCacheIgnoreUnrelatedPaths(t *testing.T) {
	dir := t.TempDir()
	c, err := Open(dir, 1024, time.Hour)
	require.NoError(t, err)
	defer c.Close()
	name, _ := c.entry("other")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0700))
	require.NoError(t, c.Delete(t.Context(), "other"))
	require.DirExists(t, filepath.Join(dir, name))
	name, _ = c.entry("empty")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	_, ok, err := c.Load(t.Context(), "empty")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestPreviewCacheCanceledCleanup(t *testing.T) {
	cache, err := Open(t.TempDir(), 10, time.Hour)
	require.NoError(t, err)
	defer cache.Close()
	require.NoError(t, cache.Store(t.Context(), "a", []byte("12345")))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, cache.sweep(ctx, 0, ""), context.Canceled)
	require.ErrorIs(t, cache.Store(ctx, "b", []byte("123456")), context.Canceled)
	require.Equal(t, int64(5), cache.used)
	got, ok, err := cache.Load(t.Context(), "a")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "12345", string(got))
}

func TestPreviewCacheReadOnlyEntry(t *testing.T) {
	dir := t.TempDir()
	seed := New(afero.NewOsFs(), dir)
	for _, key := range []string{"old", "other"} {
		require.NoError(t, seed.Store(t.Context(), key, []byte("1234")))
		name, _ := seed.entry(key)
		path := filepath.Join(dir, name)
		past := time.Now().Add(-2 * time.Hour)
		require.NoError(t, os.Chtimes(path, past, past))
		if key == "old" {
			require.NoError(t, os.Chmod(path, 0400))
			t.Cleanup(func() {
				if err := os.Chmod(path, 0600); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Error(err)
				}
			})
		}
	}
	cache, err := Open(dir, 4, time.Hour)
	require.NoError(t, err)
	defer cache.Close()
	name, _ := seed.entry("other")
	require.NoFileExists(t, filepath.Join(dir, name))
	name, _ = seed.entry("old")
	if _, err = os.Stat(filepath.Join(dir, name)); err == nil {
		require.Equal(t, int64(4), cache.used)
		require.NoError(t, cache.Store(t.Context(), "new", []byte("1")))
		_, ok, err := cache.Load(t.Context(), "new")
		require.NoError(t, err)
		require.False(t, ok)
	}
}

func TestPreviewCacheConcurrentCapacity(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	const limit = 200
	cache, err := Open(dir, limit, time.Hour)
	require.NoError(t, err)
	defer cache.Close()
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			key := fmt.Sprint(i % 32)
			if err := cache.Store(ctx, key, make([]byte, 10+i%9)); err != nil {
				t.Error(err)
			}
			if _, _, err := cache.Load(ctx, key); err != nil {
				t.Error(err)
			}
			if i%7 == 0 {
				if err := cache.Delete(ctx, key); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	var total int64
	require.NoError(t, filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	}))
	require.Positive(t, total)
	require.LessOrEqual(t, total, int64(limit))
}

func TestPreviewCacheAutomaticExpiry(t *testing.T) {
	dir := t.TempDir()
	cache, err := Open(dir, 1024, time.Second)
	require.NoError(t, err)
	defer cache.Close()
	require.NoError(t, cache.Store(t.Context(), "item", []byte("one")))
	name, _ := cache.entry("item")
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return errors.Is(err, os.ErrNotExist)
	}, 4*time.Second, 50*time.Millisecond)
}

func TestPreviewCacheSkipLinks(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	external := New(afero.NewOsFs(), other)
	require.NoError(t, external.Store(t.Context(), "item", []byte("keep me")))
	name, _ := external.entry("item")
	outside := filepath.Join(other, name)
	if err := os.Symlink(filepath.Join(other, name[:1]), filepath.Join(dir, name[:1])); err != nil {
		t.Skip("symlinks unavailable")
	}
	cache, err := Open(dir, 2, time.Hour)
	require.NoError(t, err)
	defer cache.Close()
	_, hit, _ := cache.Load(context.Background(), "item")
	require.False(t, hit)
	_ = cache.Store(t.Context(), "item", []byte("x"))
	require.NoError(t, cache.Delete(t.Context(), "item"))
	b, err := os.ReadFile(outside)
	require.NoError(t, err)
	require.Equal(t, "keep me", string(b))
}
