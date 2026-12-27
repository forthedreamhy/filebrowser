package diskcache

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
)

func TestFileCacheBoundedRead(t *testing.T) {
	root := t.TempDir()
	cache := New(afero.NewOsFs(), root)
	require.NoError(t, cache.Store(t.Context(), "item", []byte("image")))
	name, _ := cache.entry("item")
	require.NoError(t, os.Truncate(filepath.Join(root, name), 16<<20+1))
	value, hit, err := cache.Load(t.Context(), "item")
	require.NoError(t, err)
	require.False(t, hit, "oversize cache entry returned %d bytes", len(value))
}

func TestFileCache(t *testing.T) {
	ctx := context.Background()
	const (
		key            = "key"
		value          = "some text"
		newValue       = "new text"
		cacheRoot      = "/cache"
		cachedFilePath = "a/62/a62f2225bf70bfaccbc7f1ef2a397836717377de"
	)

	fs := afero.NewMemMapFs()
	cache := New(fs, "/cache")

	// store new key
	err := cache.Store(ctx, key, []byte(value))
	require.NoError(t, err)
	checkValue(ctx, t, fs, filepath.Join(cacheRoot, cachedFilePath), cache, key, value)

	// update existing key
	err = cache.Store(ctx, key, []byte(newValue))
	require.NoError(t, err)
	checkValue(ctx, t, fs, filepath.Join(cacheRoot, cachedFilePath), cache, key, newValue)

	// delete key
	err = cache.Delete(ctx, key)
	require.NoError(t, err)
	exists, err := afero.Exists(fs, filepath.Join(cacheRoot, cachedFilePath))
	require.NoError(t, err)
	require.False(t, exists)
}

// Pause a real disk write halfway through, or simulate a short write.
type splitWriteFS struct {
	afero.Fs
	paused, resume chan struct{}
}

func (fs splitWriteFS) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	file, err := fs.Fs.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return splitWriteFile{File: file, fs: fs}, nil
}

type splitWriteFile struct {
	afero.File
	fs splitWriteFS
}

func (f splitWriteFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p[:len(p)/2])
	if err != nil || f.fs.paused == nil {
		return n, err
	}
	close(f.fs.paused)
	<-f.fs.resume
	rest, err := f.File.Write(p[n:])
	return n + rest, err
}

func TestFileCacheConcurrentReplacement(t *testing.T) {
	root, ctx := t.TempDir(), t.Context()
	observer := New(afero.NewOsFs(), root)
	require.NoError(t, observer.Store(ctx, "key", []byte("old")))
	fs := splitWriteFS{afero.NewOsFs(), make(chan struct{}), make(chan struct{})}
	cache := New(fs, root)
	stored := make(chan error, 1)
	go func() { stored <- cache.Store(ctx, "key", []byte("replacement")) }()
	select {
	case <-fs.paused:
	case err := <-stored:
		require.NoError(t, err)
		t.Fatal("cache write did not reach the halfway point")
	}
	// A separate cache instance has no access to this writer's locks.
	during, ok, readErr := observer.Load(ctx, "key")
	after := make(chan string, 1)
	go func() {
		value, _, _ := cache.Load(ctx, "key")
		after <- string(value)
	}()
	close(fs.resume)
	storeErr, final := <-stored, <-after
	require.NoError(t, storeErr)
	require.NoError(t, readErr)
	require.True(t, ok)
	require.Equal(t, "old", string(during))
	require.Equal(t, "replacement", final)
}

type failedRenameFS struct{ afero.Fs }

func (failedRenameFS) Rename(string, string) error { return os.ErrPermission }

func TestFileCacheFailedStore(t *testing.T) {
	root, ctx := t.TempDir(), t.Context()
	cache := New(afero.NewOsFs(), root)
	require.NoError(t, cache.Store(ctx, "key", []byte("old")))
	for _, tc := range []struct {
		fs   afero.Fs
		want error
	}{
		{splitWriteFS{Fs: afero.NewOsFs()}, io.ErrShortWrite},
		{failedRenameFS{afero.NewOsFs()}, os.ErrPermission},
	} {
		failing := New(tc.fs, root)
		require.ErrorIs(t, failing.Store(ctx, "key", []byte("replacement")), tc.want)
		value, ok, err := cache.Load(ctx, "key")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "old", string(value))
		entries, err := os.ReadDir(filepath.Join(root, "a", "62"))
		require.NoError(t, err)
		require.Len(t, entries, 1, "failed writes should discard the temporary file")
	}
}

func checkValue(ctx context.Context, t *testing.T, fs afero.Fs, fileFullPath string, cache *FileCache, key, wantValue string) {
	t.Helper()
	// check actual file content
	b, err := afero.ReadFile(fs, fileFullPath)
	require.NoError(t, err)
	require.Equal(t, wantValue, string(b))

	// check cache content
	b, ok, err := cache.Load(ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, wantValue, string(b))
}
