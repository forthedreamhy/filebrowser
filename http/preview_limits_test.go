package fbhttp

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/afero"

	"github.com/filebrowser/filebrowser/v2/diskcache"
	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/filebrowser/filebrowser/v2/img"
)

func TestImagePreviewByteLimit(t *testing.T) {
	for _, tc := range []struct {
		ext     string
		enabled bool
	}{{".png", true}, {".png", false}, {".gif", true}, {".svg", true}} {
		fs := &previewSource{Fs: afero.NewMemMapFs()}
		file := &files.FileInfo{Fs: fs, Path: "/sample" + tc.ext, Name: "sample" + tc.ext, Extension: tc.ext, Size: img.MaxImageBytes + 1}
		req := httptest.NewRequest(http.MethodGet, "/api/preview/thumb"+file.Path, nil)
		status, err := newImagePreviews(img.New(1), diskcache.NewNoOp()).serve(httptest.NewRecorder(), req, file, PreviewSizeThumb, tc.enabled, true)
		if status != http.StatusRequestEntityTooLarge || !errors.Is(err, img.ErrImageTooLarge) || fs.opens != 0 {
			t.Errorf("ext=%s enabled=%t: status %d err %v opened %d, want 413 without opening source", tc.ext, tc.enabled, status, err, fs.opens)
		}
	}
}

func TestImagePreviewDimensionsAndDownload(t *testing.T) {
	var buf bytes.Buffer
	// A small frame on a large logical canvas avoids allocating a large image in the test.
	frame := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White})
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: []*image.Paletted{frame}, Delay: []int{0}, Config: image.Config{ColorModel: frame.Palette, Width: 8000, Height: 6000}}); err != nil {
		t.Fatal(err)
	}
	fs := afero.NewMemMapFs()
	file := &files.FileInfo{Fs: fs, Path: "/large.gif", Name: "large.gif", Extension: ".gif", Size: int64(buf.Len())}
	if err := afero.WriteFile(fs, file.Path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/preview/big/large.gif", nil)
	status, err := newImagePreviews(img.New(1), diskcache.NewNoOp()).serve(httptest.NewRecorder(), req, file, PreviewSizeBig, true, true)
	if status != http.StatusRequestEntityTooLarge || !errors.Is(err, img.ErrImageTooLarge) {
		t.Errorf("preview: status=%d err=%v", status, err)
	}
	rec := httptest.NewRecorder()
	if _, err := rawFileHandler(rec, httptest.NewRequest(http.MethodGet, "/api/raw/large.gif", nil), file); err != nil || rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), buf.Bytes()) {
		t.Errorf("download changed: status=%d err=%v", rec.Code, err)
	}
}

type stalledResizer struct {
	*img.Service
	calls   atomic.Int32
	release chan struct{}
}

func (s *stalledResizer) Resize(ctx context.Context, _ io.Reader, _, _ int, out io.Writer, _ ...img.Option) error {
	s.calls.Add(1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
		_, err := out.Write([]byte("preview"))
		return err
	}
}

func stalledPreview(t *testing.T) (*imagePreviews, *stalledResizer, *files.FileInfo) {
	t.Helper()
	svc := &stalledResizer{Service: img.New(1), release: make(chan struct{})}
	fs := afero.NewMemMapFs()
	file := &files.FileInfo{Fs: fs, Path: "/photo.jpg", Name: "photo.jpg", Extension: ".jpg"}
	if err := afero.WriteFile(fs, file.Path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	return newImagePreviews(svc, diskcache.NewNoOp()), svc, file
}

func TestImagePreviewCoalesces(t *testing.T) {
	for _, cancelLeader := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			previews, svc, file := stalledPreview(t)
			serve := func(ctx context.Context) {
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/preview/thumb/photo.jpg", nil)
				rec := httptest.NewRecorder()
				status, err := previews.serve(rec, req, file, PreviewSizeThumb, true, true)
				if ctx.Err() != nil && errors.Is(err, context.Canceled) {
					return
				}
				if status != 0 || err != nil || rec.Body.String() != "preview" {
					t.Errorf("status %d err %v", status, err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go serve(ctx)
			synctest.Wait()
			for range 5 {
				go serve(t.Context())
			}
			synctest.Wait()
			want := int32(1)
			if cancelLeader {
				cancel()
				synctest.Wait()
				want++
			}
			close(svc.release)
			synctest.Wait()
			if svc.calls.Load() != want || len(previews.active) != 0 {
				t.Errorf("calls %d, want %d, active slots %d", svc.calls.Load(), want, len(previews.active))
			}
		})
	}
}

func TestImagePreviewBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		previews, svc, file := stalledPreview(t)
		serve := func() {
			req := httptest.NewRequest(http.MethodGet, "/api/preview/thumb/photo.jpg", nil)
			rec := httptest.NewRecorder()
			status, _ := previews.serve(rec, req, file, PreviewSizeThumb, true, true)
			if status != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
				t.Errorf("status %d, want 503 and Retry-After", status)
			}
		}
		for range cap(previews.active) {
			previews.active <- struct{}{}
		}
		serve()
		if svc.calls.Load() != 0 {
			t.Error("started work after reaching admission limit")
		}
		for range cap(previews.active) {
			<-previews.active
		}
		start := time.Now()
		serve()
		if time.Since(start) != previewTimeout || len(previews.active) != 0 || svc.calls.Load() != 1 {
			t.Error("preview should time out and release its slot")
		}
	})
}
