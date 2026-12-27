package diskcache

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/spf13/afero"
)

// A resized preview should never require reading an arbitrary file into RAM.
const maxEntryBytes = 16 << 20

type cacheFS interface {
	Open(string) (afero.File, error)
	OpenFile(string, int, os.FileMode) (afero.File, error)
	MkdirAll(string, os.FileMode) error
	Rename(string, string) error
	Remove(string) error
}

type FileCache struct {
	fs     cacheFS
	maxAge time.Duration
	// Bound lock memory independently of the number of preview versions.
	locks [64]sync.RWMutex
}

func New(fs afero.Fs, root string) *FileCache {
	return &FileCache{
		fs: afero.NewBasePathFs(fs, root),
	}
}

func (f *FileCache) entry(key string) (string, *sync.RWMutex) {
	sum := sha1.Sum([]byte(key))
	hash := hex.EncodeToString(sum[:])
	return filepath.Join(hash[:1], hash[1:3], hash), f.lock(hash)
}

func (f *FileCache) lock(hash string) *sync.RWMutex {
	index, _ := strconv.ParseUint(hash[:2], 16, 8)
	return &f.locks[index%uint64(len(f.locks))]
}

func (f *FileCache) Store(ctx context.Context, key string, value []byte) error {
	if len(value) == 0 || len(value) > maxEntryBytes {
		return nil
	}
	fileName, mu := f.entry(key)
	mu.Lock()
	defer mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	dir := filepath.Dir(fileName)
	if err := f.fs.MkdirAll(dir, 0700); err != nil {
		return err
	}

	// Publish only a complete file, retaining the previous version on failure.
	tmpName := filepath.Join(dir, ".preview-"+rand.Text())
	tmp, err := f.fs.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := tmp.Write(value)
	if err == nil && n != len(value) {
		err = io.ErrShortWrite
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = f.fs.Rename(tmpName, fileName)
	}
	if err != nil {
		_ = f.fs.Remove(tmpName)
	}
	return err
}

func (f *FileCache) Load(ctx context.Context, key string) (value []byte, exist bool, err error) {
	fileName, mu := f.entry(key)
	mu.RLock()
	defer mu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	file, err := f.fs.Open(fileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxEntryBytes || (f.maxAge > 0 && time.Since(info.ModTime()) >= f.maxAge) {
		return nil, false, nil
	}
	value = make([]byte, info.Size())
	if _, err = io.ReadFull(file, value); err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (f *FileCache) Delete(_ context.Context, key string) error {
	fileName, mu := f.entry(key)
	mu.Lock()
	defer mu.Unlock()

	if err := f.fs.Remove(fileName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
