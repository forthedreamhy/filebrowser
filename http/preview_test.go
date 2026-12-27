package fbhttp

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/mux"
	"github.com/spf13/afero"

	"github.com/filebrowser/filebrowser/v2/diskcache"
	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/filebrowser/filebrowser/v2/img"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

type cancelingResizer struct {
	*img.Service
	cancel context.CancelFunc
}

func (s cancelingResizer) Resize(ctx context.Context, _ io.Reader, _, _ int, _ io.Writer, _ ...img.Option) error {
	// Simulate a client leaving while the resize waits for a worker.
	s.cancel()
	return ctx.Err()
}

func TestImagePreviewCancelsQueuedResize(t *testing.T) {
	fs := afero.NewMemMapFs()
	file := &files.FileInfo{Fs: fs, Path: "/photo.jpg", Name: "photo.jpg", Extension: ".jpg"}
	if err := afero.WriteFile(fs, file.Path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/preview/thumb/photo.jpg", http.NoBody)
	svc := cancelingResizer{Service: img.New(1), cancel: cancel}
	_, err := newImagePreviews(svc, diskcache.NewNoOp()).serve(httptest.NewRecorder(), req, file, PreviewSizeThumb, true, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("resize error = %v, want context.Canceled", err)
	}
}

type previewSource struct {
	afero.Fs
	opens int
}

func (fs *previewSource) Open(name string) (afero.File, error) {
	fs.opens++
	return fs.Fs.Open(name)
}

type previewCacheProbe struct {
	FileCache
	loads, hits int
}

func (c *previewCacheProbe) Load(ctx context.Context, key string) ([]byte, bool, error) {
	c.loads++
	data, ok, err := c.FileCache.Load(ctx, key)
	if ok {
		c.hits++
	}
	return data, ok, err
}

func writePreviewPNG(t *testing.T, dir string, shade color.RGBA, modified time.Time) {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			picture.SetRGBA(x, y, shade)
		}
	}
	// Fixed lengths isolate mtime precision and team scope from size changes.
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, picture); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "photo.png")
	if err := os.WriteFile(name, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, modified, modified); err != nil {
		t.Fatal(err)
	}
}

func TestImagePreviewCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := t.TempDir(), t.TempDir()
		mtime := time.Unix(1750000000, 100000000)
		writePreviewPNG(t, a, color.RGBA{R: 255, A: 255}, mtime)
		writePreviewPNG(t, b, color.RGBA{B: 255, A: 255}, mtime)
		key := []byte(rand.Text())
		st := scopedUserStorage(t, a, users.Permissions{Download: true}, key)
		token := signToken(t, st, key)
		src := &previewSource{Fs: afero.NewOsFs()}
		cache := &previewCacheProbe{FileCache: diskcache.New(afero.NewOsFs(), t.TempDir())}
		handler := handle(previewHandler(img.New(1), cache, true, true), "/api/preview", st, &settings.Server{})
		serve := func(dir, size string, headers http.Header) *httptest.ResponseRecorder {
			t.Helper()
			u := st.Users.(*customFSUser)
			u.fs, u.followExternal = files.NewScopedFs(src, dir), true
			src.opens = 0
			req := httptest.NewRequest(http.MethodGet, "/api/preview/"+size+"/photo.png?inline=true", http.NoBody)
			req.Header.Set("X-Auth", token)
			for name, values := range headers {
				req.Header[name] = values
			}
			req = mux.SetURLVars(req, map[string]string{"path": "photo.png", "size": size})
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec
		}

		first := serve(a, "thumb", nil)
		tag := first.Header().Get("ETag")
		if first.Code != 200 || tag == "" || first.Header().Get("Cache-Control") != fileCacheControl {
			t.Error("missing private preview validator")
		}
		if first.Header().Get("Content-Type") != "image/jpeg" || http.DetectContentType(first.Body.Bytes()) != "image/jpeg" {
			t.Errorf("thumbnail: declared %q, detected %q, want JPEG", first.Header().Get("Content-Type"), http.DetectContentType(first.Body.Bytes()))
		}
		if src.opens != 1 {
			t.Errorf("cold preview opened the source %d times, want 1", src.opens)
		}
		hit := serve(a, "thumb", nil)
		if cache.hits != 1 || !bytes.Equal(hit.Body.Bytes(), first.Body.Bytes()) || src.opens != 0 {
			t.Errorf("expected a disk hit without source reads, got %d hits and %d opens", cache.hits, src.opens)
		}
		loads := cache.loads
		for _, match := range []string{tag, "W/" + tag} {
			unchanged := serve(a, "thumb", http.Header{"If-None-Match": {match}})
			if unchanged.Code != 304 || unchanged.Body.Len() != 0 || cache.loads != loads || src.opens != 0 {
				t.Errorf("conditional preview: status %d, cache reads %d, source opens %d", unchanged.Code, cache.loads-loads, src.opens)
			}
		}
		if rec := serve(a, "thumb", http.Header{"If-None-Match": {tag}, "X-Auth": nil}); rec.Code != 401 || cache.loads != loads {
			t.Error("revalidation must require authentication")
		}
		if rec := serve(a, "thumb", http.Header{"If-None-Match": {`"other", ` + tag}}); rec.Code != 304 {
			t.Error("a matching ETag in a list must still revalidate")
		}
		other := serve(b, "thumb", http.Header{"If-None-Match": {tag}})
		if other.Code != 200 || bytes.Equal(other.Body.Bytes(), first.Body.Bytes()) {
			t.Error("same-named images in different team roots must have independent thumbnails")
		}
		if other.Header().Get("ETag") == tag {
			t.Error("same-named images in different team roots must have independent validators")
		}
		writePreviewPNG(t, a, color.RGBA{G: 255, A: 255}, mtime.Add(200*time.Millisecond))
		updated := serve(a, "thumb", http.Header{"If-Modified-Since": {mtime.UTC().Format(http.TimeFormat)}})
		if updated.Code != 200 || bytes.Equal(updated.Body.Bytes(), first.Body.Bytes()) {
			t.Error("same-second replacement returned stale thumbnail")
		}
		if updated.Header().Get("ETag") == tag {
			t.Error("same-second replacement must change the validator")
		}
		revalidateThumb := http.Header{"If-None-Match": {updated.Header().Get("ETag")}}
		big := serve(a, "big", revalidateThumb)
		if big.Code != 200 || http.DetectContentType(big.Body.Bytes()) != "image/png" {
			t.Error("large preview must not reuse thumbnail bytes")
		}
		handler = handle(previewHandler(img.New(1), cache, false, true), "/api/preview", st, &settings.Server{})
		original, err := os.ReadFile(filepath.Join(a, "photo.png"))
		if err != nil {
			t.Fatal(err)
		}
		if raw := serve(a, "thumb", revalidateThumb); raw.Code != 200 || !bytes.Equal(raw.Body.Bytes(), original) {
			t.Error("disabled thumbnails must return the original file")
		}
	})
}
