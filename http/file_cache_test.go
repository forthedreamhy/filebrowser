package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/afero"

	"github.com/filebrowser/filebrowser/v2/files"
)

func TestFileRevalidation(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 100000000, time.UTC)
	open := func(content string) *files.FileInfo {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "same.vtt"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return &files.FileInfo{Fs: files.NewScopedFs(afero.NewOsFs(), dir), Path: "/same.vtt", Name: "same.vtt", ModTime: now, Size: int64(len(content))}
	}
	a, b := open("WEBVTT\n\nA"), open("WEBVTT\n\nB")
	for name, serve := range map[string]func(http.ResponseWriter, *http.Request, *files.FileInfo) (int, error){"raw": rawFileHandler, "subtitle": subtitleFileHandler} {
		t.Run(name, func(t *testing.T) {
			get := func(file *files.FileInfo, headers map[string]string, want int) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest("GET", "/same.vtt?inline=true", nil)
				for k, v := range headers {
					r.Header.Set(k, v)
				}
				rec := httptest.NewRecorder()
				if _, err := serve(rec, r, file); err != nil {
					t.Fatal(err)
				}
				if rec.Code != want {
					t.Errorf("got %d, want %d", rec.Code, want)
				}
				return rec
			}
			a.ModTime = now
			first := get(a, nil, 200)
			tag := first.Header().Get("ETag")
			if tag == "" || strings.Contains(tag, "same.vtt") {
				t.Error("missing or non-opaque validator")
			}
			cached := map[string]string{"If-None-Match": tag, "If-Modified-Since": now.Format(http.TimeFormat)}
			if rec := get(a, cached, 304); rec.Body.Len() != 0 {
				t.Error("unexpected 304 body")
			}
			if rec := get(b, cached, 200); !strings.HasSuffix(rec.Body.String(), "B") {
				t.Error("another directory must serve its own copy")
			}
			get(b, map[string]string{"If-Modified-Since": now.Format(http.TimeFormat)}, 200)
			get(b, map[string]string{"Range": "bytes=1-2", "If-Range": tag}, 200)
			get(a, map[string]string{"Range": "bytes=1-2", "If-Range": tag}, 206)
			a.ModTime = now.Add(100 * time.Millisecond)
			get(a, cached, 200)
		})
	}
}
