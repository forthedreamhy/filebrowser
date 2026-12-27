package fbhttp

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

func TestPrivateFileHeaders(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte("example"), 0o600); err != nil {
		t.Fatal(err)
	}
	key := []byte(rand.Text())
	perm := users.Permissions{Download: true}
	store := scopedUserStorage(t, root, perm, key)
	handler := handle(rawHandler, "", store, &settings.Server{Root: root})
	req := httptest.NewRequest(http.MethodGet, "/sample.txt", http.NoBody)
	req.Header.Set("X-Auth", signToken(t, store, key))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
	for header, want := range map[string]string{
		"Cache-Control":          "private, no-cache",
		"Referrer-Policy":        "no-referrer",
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "SAMEORIGIN",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}
