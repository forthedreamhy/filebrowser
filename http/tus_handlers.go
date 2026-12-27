package fbhttp

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/spf13/afero"
)

// maxPatchDrainBytes bounds how much of a rejected PATCH body is discarded to
// keep the connection reusable. It comfortably covers a default-sized chunk;
// beyond that the body is not worth reading just to throw away.
const maxPatchDrainBytes = 32 << 20 // 32MB

var errTusBusy = errors.New("upload in progress")

// Opening a file must never truncate it before taking the lock. The native
// lock belongs to the scoped file handle, not to a process or a cache lease.
// Closing the handle (including on process exit) releases it.
func openTusFile(d *data, cache UploadCache, path, method string, flags int) (afero.File, int, error) {
	file, err := d.user.Fs.OpenFile(path, flags, d.settings.FileMode)
	if err != nil {
		return nil, errToStatus(err), err
	}
	raw := file
	for {
		wrapper, ok := raw.(*afero.BasePathFile)
		if !ok {
			break
		}
		raw = wrapper.File
	}
	native, ok := raw.(*os.File)
	var locked *os.File
	if ok {
		locked, err = lockTusFile(native, method)
	} else {
		err = errors.ErrUnsupported
	}
	if errors.Is(err, errors.ErrUnsupported) {
		// Non-disk test filesystems can still use the single-server guard.
		// Never silently drop protection for shared upload metadata.
		if _, local := cache.(*memoryUploadCache); local {
			return file, 0, nil
		}
	}
	if err != nil {
		_ = file.Close()
		if errors.Is(err, errTusBusy) {
			return nil, http.StatusConflict, err
		}
		return nil, http.StatusServiceUnavailable, err
	}
	if locked != native {
		_ = file.Close()
		file = locked
	}
	// An unlink/recreate can finish between OpenFile and Lock. An old
	// handle must not commit or cancel the new upload at this path.
	held, err := file.Stat()
	if err == nil {
		var current os.FileInfo
		current, err = d.user.Fs.Stat(path)
		if err == nil && !os.SameFile(held, current) {
			err = errTusBusy
		}
	}
	if err != nil {
		_ = file.Close()
		if errors.Is(err, errTusBusy) {
			return nil, http.StatusConflict, err
		}
		return nil, errToStatus(err), err
	}
	return file, 0, nil
}

// drainRequestBody discards what the client already put on the wire for a
// request the handler answered without reading. net/http only drains 256KiB on
// its own before giving up and closing the connection, and a connection closed
// while the client is still streaming a chunk reaches the browser as a transport
// error instead of the status we replied with. The client then cannot tell a
// conflict from a network fault, retries blindly, and the upload stalls.
func drainRequestBody(r *http.Request) {
	if r.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxPatchDrainBytes))
}

// keepUploadActive periodically touches the cache entry to prevent eviction during transfer
func keepUploadActive(cache UploadCache, filePath string) func() {
	stop := make(chan bool)

	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				cache.Touch(filePath)
			}
		}
	}()

	return func() {
		close(stop)
	}
}

// Capture file identity from the open handle. On Windows, Stat on a path can
// defer resolving the file ID until SameFile is called, after replacement.
func registerTusFile(d *data, cache UploadCache, key, path string, file afero.File, length int64) error {
	original, err := file.Stat()
	if err != nil {
		return err
	}
	return cache.Register(key, length, func() error {
		// Do not open a replacement directory or named pipe for writing.
		info, err := d.user.Fs.Stat(path)
		if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
			return nil
		}
		if err != nil {
			return err
		}
		locked, _, err := openTusFile(d, cache, path, http.MethodDelete, os.O_WRONLY)
		if errors.Is(err, errTusBusy) || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer locked.Close()
		current, err := locked.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(original, current) || original.Size() != current.Size() || !original.ModTime().Equal(current.ModTime()) {
			return nil
		}
		return d.user.Fs.Remove(path)
	})
}

func completeTusUpload(d *data, path string) {
	d.uploadComplete = true
	_ = d.RunHook(func() error { return nil }, "upload", path, "", d.user)
}

func tusPostHandler(cache UploadCache) handleFunc {
	return withUser(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		if !d.user.Perm.Create || !d.Check(r.URL.Path) {
			return http.StatusForbidden, nil
		}

		uploadLength, err := getUploadLength(r)
		if err != nil || uploadLength < 0 {
			return http.StatusBadRequest, errors.New("invalid upload length")
		}

		file, err := files.NewFileInfo(&files.FileOptions{
			Fs:         d.user.Fs,
			Path:       r.URL.Path,
			Modify:     d.user.Perm.Modify,
			Expand:     false,
			ReadHeader: d.server.TypeDetectionByHeader,
			Checker:    d,
		})
		switch {
		case errors.Is(err, afero.ErrFileNotFound):
			dirPath := filepath.Dir(r.URL.Path)
			if _, statErr := d.user.Fs.Stat(dirPath); os.IsNotExist(statErr) {
				if mkdirErr := d.user.Fs.MkdirAll(dirPath, d.settings.DirMode); mkdirErr != nil {
					return http.StatusInternalServerError, err
				}
			}
		case err != nil:
			return errToStatus(err), err
		}

		fileFlags := os.O_CREATE | os.O_EXCL | os.O_WRONLY

		// if file exists
		if file != nil {
			if file.IsDir || files.IsNamedPipe(file.Mode) {
				return http.StatusBadRequest, fmt.Errorf("cannot upload to a directory %s", file.RealPath())
			}

			// Existing files will remain untouched unless explicitly instructed to override
			if r.URL.Query().Get("override") != "true" {
				return http.StatusConflict, nil
			}

			// Permission for overwriting the file
			if !d.user.Perm.Modify {
				return http.StatusForbidden, nil
			}

			fileFlags = os.O_WRONLY
		}

		openFile, status, err := openTusFile(d, cache, r.URL.Path, r.Method, fileFlags)
		if err != nil {
			return status, err
		}
		defer openFile.Close()
		overwrite := file != nil

		file, err = files.NewFileInfo(&files.FileOptions{
			Fs:         d.user.Fs,
			Path:       r.URL.Path,
			Modify:     d.user.Perm.Modify,
			Expand:     false,
			ReadHeader: false,
			Checker:    d,
			Content:    false,
		})
		if err != nil {
			return errToStatus(err), err
		}

		// Register shared metadata while holding the file lock and before
		// truncating an existing file. A Redis failure must preserve its bytes.
		key := file.RealPath()
		_, shared := cache.(*redisUploadCache)
		if uploadLength == 0 {
			err = cache.Complete(key)
		} else if shared {
			err = cache.Register(key, uploadLength, nil)
		}
		if err != nil {
			if !overwrite {
				// Only remove the empty file created by this exclusive POST.
				if removeErr := d.user.Fs.Remove(r.URL.Path); removeErr != nil {
					return http.StatusServiceUnavailable, errors.Join(err, removeErr)
				}
			}
			return http.StatusServiceUnavailable, err
		}
		if overwrite {
			if err := openFile.Truncate(0); err != nil {
				if shared && uploadLength != 0 {
					err = errors.Join(err, cache.Complete(key))
				}
				return errToStatus(err), err
			}
		}
		// tus-js-client finishes an empty file at POST without sending PATCH.
		if uploadLength == 0 {
			completeTusUpload(d, r.URL.Path)
		} else if !shared {
			if err := registerTusFile(d, cache, key, r.URL.Path, openFile, uploadLength); err != nil {
				return errToStatus(err), err
			}
		}

		basePath := "/" + strings.Trim(strings.TrimSpace(d.server.BaseURL), "/")
		if basePath == "/" {
			basePath = ""
		}

		w.Header().Set("Location", basePath+"/api/tus"+r.URL.EscapedPath())
		return http.StatusCreated, nil
	})
}

func tusHeadHandler(cache UploadCache) handleFunc {
	return withUser(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		w.Header().Set("Cache-Control", "no-store")
		if !d.user.Perm.Create || !d.Check(r.URL.Path) {
			return http.StatusForbidden, nil
		}

		file, err := files.NewFileInfo(&files.FileOptions{
			Fs:         d.user.Fs,
			Path:       r.URL.Path,
			Modify:     d.user.Perm.Modify,
			Expand:     false,
			ReadHeader: d.server.TypeDetectionByHeader,
			Checker:    d,
		})
		if err != nil {
			return errToStatus(err), err
		}

		if file.IsDir || files.IsNamedPipe(file.Mode) {
			return http.StatusNotFound, nil
		}
		openFile, status, err := openTusFile(d, cache, r.URL.Path, r.Method, os.O_RDONLY)
		// Only 423 makes tus-js-client retry HEAD without starting a new POST.
		if errors.Is(err, errTusBusy) {
			return http.StatusLocked, err
		}
		if err != nil {
			return status, err
		}
		defer openFile.Close()
		current, err := openFile.Stat()
		if err != nil {
			return errToStatus(err), err
		}
		uploadLength, err := cache.GetLength(file.RealPath())
		if errors.Is(err, errUploadStore) {
			return http.StatusLocked, err
		}
		if err != nil {
			return http.StatusNotFound, err
		}

		w.Header().Set("Upload-Offset", strconv.FormatInt(current.Size(), 10))
		w.Header().Set("Upload-Length", strconv.FormatInt(uploadLength, 10))

		return http.StatusOK, nil
	})
}

func tusPatchHandler(cache UploadCache) handleFunc {
	var writers sync.Map
	return withUser(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		status, err := tusPatchUpload(w, r, d, cache, &writers)
		// A rejected chunk is still a chunk the client is streaming: read what is
		// left of it so the answer reaches the client on a connection that stays
		// usable, instead of being lost to a reset.
		if status >= 400 {
			drainRequestBody(r)
		}
		return status, err
	})
}

func tusPatchUpload(w http.ResponseWriter, r *http.Request, d *data, cache UploadCache, writers *sync.Map) (status int, err error) {
	if !d.user.Perm.Create || !d.Check(r.URL.Path) {
		return http.StatusForbidden, nil
	}
	if r.Header.Get("Content-Type") != "application/offset+octet-stream" {
		return http.StatusUnsupportedMediaType, nil
	}

	uploadOffset, err := getUploadOffset(r)
	if err != nil {
		return http.StatusBadRequest, fmt.Errorf("invalid upload offset")
	}

	file, err := files.NewFileInfo(&files.FileOptions{
		Fs:         d.user.Fs,
		Path:       r.URL.Path,
		Modify:     d.user.Perm.Modify,
		Expand:     false,
		ReadHeader: d.server.TypeDetectionByHeader,
		Checker:    d,
	})

	switch {
	case errors.Is(err, afero.ErrFileNotFound):
		return http.StatusNotFound, nil
	case err != nil:
		return errToStatus(err), err
	}

	// Only one PATCH may validate, write or roll back a given upload at a
	// time. O_APPEND alone cannot keep overlapping chunks from interleaving.
	path := file.RealPath()
	if _, busy := writers.LoadOrStore(path, struct{}{}); busy {
		return http.StatusConflict, nil
	}
	defer writers.Delete(path)

	if file.IsDir || files.IsNamedPipe(file.Mode) {
		return http.StatusBadRequest, fmt.Errorf("cannot upload to a directory %s", file.RealPath())
	}

	// Windows append-only handles lack FILE_WRITE_DATA, so Truncate would
	// fail during rollback. Use the same scoped handle for seek and rollback.
	flags := os.O_WRONLY
	if runtime.GOOS != "windows" {
		flags |= os.O_APPEND
	}
	openFile, status, err := openTusFile(d, cache, r.URL.Path, r.Method, flags)
	if err != nil {
		return status, err
	}
	defer openFile.Close()
	uploadLength, err := cache.GetLength(path)
	if errors.Is(err, errUploadStore) {
		return http.StatusServiceUnavailable, err
	}
	if err != nil {
		return http.StatusNotFound, err
	}
	if uploadOffset > uploadLength {
		return http.StatusBadRequest, fmt.Errorf("upload offset %d exceeds declared length %d", uploadOffset, uploadLength)
	}

	end, err := openFile.Seek(0, io.SeekEnd)
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("could not seek file: %w", err)
	}
	if end != uploadOffset {
		return http.StatusConflict, nil
	}
	remaining := uploadLength - uploadOffset
	if r.ContentLength > remaining {
		return http.StatusRequestEntityTooLarge, fmt.Errorf("upload exceeds declared length of %d bytes", uploadLength)
	}

	// Prevent the upload from being evicted during the transfer.
	stop := keepUploadActive(cache, path)
	defer stop()

	if _, local := cache.(*memoryUploadCache); local {
		// A partial write or rollback also changes the file's modification
		// time. Refresh the cleanup snapshot before releasing the lock.
		defer func() {
			if !d.uploadComplete {
				if e := registerTusFile(d, cache, path, r.URL.Path, openFile, uploadLength); e != nil && err == nil {
					status, err = errToStatus(e), e
				}
			}
		}()
	}

	// The server closes the request body once the handler returns; closing it
	// here would run before the caller gets to drain a rejected chunk, so every
	// status raised below this point would still cost the connection.
	//
	// Probe a streaming body separately so even a temporary write never
	// exceeds Upload-Length, and the length limit cannot overflow.
	bytesWritten, err := io.Copy(openFile, io.LimitReader(r.Body, remaining))
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("could not write to file: %w", err)
	}
	if bytesWritten == remaining {
		var extra [1]byte
		if _, readErr := io.ReadFull(r.Body, extra[:]); readErr != io.EOF {
			if truncErr := openFile.Truncate(uploadOffset); truncErr != nil {
				return http.StatusInternalServerError, fmt.Errorf("could not truncate file: %w", truncErr)
			}
			if readErr != nil {
				return http.StatusInternalServerError, fmt.Errorf("could not finish reading chunk: %w", readErr)
			}
			return http.StatusRequestEntityTooLarge, fmt.Errorf("upload exceeds declared length of %d bytes", uploadLength)
		}
	}

	// Sync the file to ensure all data is written to storage
	// to prevent file corruption.
	if err := openFile.Sync(); err != nil {
		return http.StatusInternalServerError, fmt.Errorf("could not sync file: %w", err)
	}

	newOffset := uploadOffset + bytesWritten
	w.Header().Set("Upload-Offset", strconv.FormatInt(newOffset, 10))

	if newOffset >= uploadLength {
		if err := cache.Complete(path); err != nil {
			return http.StatusServiceUnavailable, err
		}
		completeTusUpload(d, r.URL.Path)
	}

	return http.StatusNoContent, nil
}

func tusDeleteHandler(cache UploadCache) handleFunc {
	return withUser(func(_ http.ResponseWriter, r *http.Request, d *data) (int, error) {
		if r.URL.Path == "/" || !d.user.Perm.Delete {
			return http.StatusForbidden, nil
		}

		file, err := files.NewFileInfo(&files.FileOptions{
			Fs:         d.user.Fs,
			Path:       r.URL.Path,
			Modify:     d.user.Perm.Modify,
			Expand:     false,
			ReadHeader: d.server.TypeDetectionByHeader,
			Checker:    d,
		})
		if err != nil {
			return errToStatus(err), err
		}

		if file.IsDir || files.IsNamedPipe(file.Mode) {
			return http.StatusNotFound, nil
		}
		openFile, status, err := openTusFile(d, cache, r.URL.Path, r.Method, os.O_WRONLY)
		if err != nil {
			return status, err
		}
		defer openFile.Close()
		path := file.RealPath()
		length, err := cache.GetLength(path)
		if errors.Is(err, errUploadStore) {
			return http.StatusServiceUnavailable, err
		}
		if err != nil {
			return http.StatusNotFound, err
		}

		// Once the path disappears another replica can create a new inode
		// and register the same key. Complete the old entry while locked.
		uploadPath := r.URL.Path
		if err := cache.Complete(path); err != nil {
			return http.StatusServiceUnavailable, err
		}
		if err := d.user.Fs.Remove(uploadPath); err != nil {
			if restoreErr := registerTusFile(d, cache, path, uploadPath, openFile, length); restoreErr != nil {
				return errToStatus(restoreErr), restoreErr
			}
			return errToStatus(err), err
		}

		return http.StatusNoContent, nil
	})
}

func getUploadLength(r *http.Request) (int64, error) {
	uploadOffset, err := strconv.ParseInt(r.Header.Get("Upload-Length"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid upload length: %w", err)
	}
	return uploadOffset, nil
}

func getUploadOffset(r *http.Request) (int64, error) {
	uploadOffset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid upload offset: %w", err)
	}
	return uploadOffset, nil
}
