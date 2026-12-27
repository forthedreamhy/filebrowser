package fbhttp

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/spf13/afero"

	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/filebrowser/filebrowser/v2/users"
)

func tusReplica(t *testing.T, scope string, cache UploadCache) *tusTestFixture {
	t.Helper()
	key := []byte(rand.Text())
	st := scopedUserStorage(t, scope, users.Permissions{Create: true, Modify: true, Delete: true}, key)
	// Use one scoped filesystem as in production, with the on-disk path
	// as upload key. The child process seeds its length cache independently.
	st.Users = &customFSUser{Store: st.Users, fs: files.NewScopedFs(afero.NewOsFs(), scope), followExternal: true}
	srv := newTusTestServer(t, st, cache)
	return &tusTestFixture{srv: srv, client: srv.Client(), scope: scope, token: signToken(t, st, key)}
}

func TestTusUnavailableUploadStore(t *testing.T) {
	client := redis.NewClient(&redis.Options{})
	// A closed client fails locally, without connecting to a real service.
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	scope := t.TempDir()
	f := tusReplica(t, scope, &redisUploadCache{client: client})
	path := filepath.Join(scope, "sample.bin")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodHead, http.MethodPatch, http.MethodDelete, http.MethodPost} {
		req, err := http.NewRequest(method, f.srv.URL+"/api/tus/sample.bin?override=true", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Auth", f.token)
		req.Header.Set("Upload-Length", "8")
		req.Header.Set("Upload-Offset", "0")
		req.Header.Set("Content-Type", "application/offset+octet-stream")
		res, err := f.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		want := http.StatusServiceUnavailable
		if method == http.MethodHead {
			want = http.StatusLocked
		}
		if res.StatusCode != want {
			t.Errorf("%s: got %d, want %d", method, res.StatusCode, want)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "existing" {
		t.Error("shared metadata failure changed the file")
	}
	req, err := http.NewRequest(http.MethodPost, f.srv.URL+"/api/tus/new.bin", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Auth", f.token)
	req.Header.Set("Upload-Length", "8")
	res, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if _, err := os.Stat(filepath.Join(scope, "new.bin")); !os.IsNotExist(err) || res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("failed registration should not leave a new file: %d, %v", res.StatusCode, err)
	}
}

func TestTusReplicaExclusion(t *testing.T) {
	scope := t.TempDir()
	cache := newMemoryUploadCache()
	t.Cleanup(cache.Close)
	// Independent routers and databases, sharing just the filesystem and the
	// upload-length store as two production instances would.
	first := tusReplica(t, scope, cache)
	second := tusReplica(t, scope, cache)
	url := first.create(t, "sample.bin", 8)
	res, _ := first.patch(t, url, 0, []byte("old"))
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("initial PATCH: %d", res.StatusCode)
	}
	finish := first.pausePatch(t, url, 3)
	otherURL := second.srv.URL + "/api/tus/sample.bin"
	for _, method := range []string{http.MethodHead, http.MethodGet, http.MethodPatch, http.MethodPost, http.MethodDelete} {
		req, err := http.NewRequest(method, otherURL+"?override=true", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Auth", second.token)
		req.Header.Set("Upload-Length", "8")
		req.Header.Set("Upload-Offset", "3")
		req.Header.Set("Content-Type", "application/offset+octet-stream")
		res, err := second.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		want := http.StatusConflict
		if method == http.MethodHead || method == http.MethodGet {
			want = http.StatusLocked
		}
		if res.StatusCode != want {
			t.Errorf("concurrent %s: got %d, want %d", method, res.StatusCode, want)
		}
	}
	// Normal readers and unrelated uploads must remain available.
	target := filepath.Join(scope, "sample.bin")
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Errorf("original unavailable or changed, length=%d err=%v", len(got), err)
	}
	another := second.create(t, "other.bin", 1)
	res, _ = second.patch(t, another, 0, []byte("x"))
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Errorf("unrelated PATCH: %d", res.StatusCode)
	}

	// A late overflow must roll back before the other process can resume.
	if status := finish("toolong"); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("overflow status %d", status)
	}
	res, _ = second.patch(t, otherURL, 3, []byte("final"))
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("PATCH after rollback: %d", res.StatusCode)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "oldfinal" {
		t.Errorf("resumed bytes differ: length=%d err=%v", len(got), err)
	}
}

func TestTusZeroLengthPostCompletes(t *testing.T) {
	scope := t.TempDir()
	cache := newMemoryUploadCache()
	t.Cleanup(cache.Close)
	first := tusReplica(t, scope, cache)
	first.create(t, "empty.txt", 0)
	path := filepath.Join(scope, "empty.txt")
	if _, err := cache.GetLength(path); err == nil {
		t.Fatal("a zero-length upload must not be scheduled for expiry")
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("missing empty file after creation: %v", err)
	}
}

func TestTusDelayedExpiry(t *testing.T) {
	for _, scenario := range []string{"abandoned", "rollback", "replaced", "overridden", "empty override", "edited"} {
		t.Run(scenario, func(t *testing.T) {
			scope := t.TempDir()
			cache := newMemoryUploadCache()
			t.Cleanup(cache.Close)
			first := tusReplica(t, scope, cache)
			path := filepath.Join(scope, "sample.bin")
			url := first.create(t, "sample.bin", 10)
			res, _ := first.patch(t, url, 0, []byte("part"))
			res.Body.Close()
			if res.StatusCode != http.StatusNoContent {
				t.Fatalf("initial PATCH status %d", res.StatusCode)
			}
			if scenario == "rollback" {
				res, _ := first.patchReader(t, url, 4, io.NopCloser(bytes.NewReader([]byte("toolong"))))
				res.Body.Close()
				if res.StatusCode != http.StatusRequestEntityTooLarge {
					t.Fatalf("over-length PATCH status %d", res.StatusCode)
				}
			}
			// Capture a queued eviction, as ttlcache dispatches callbacks asynchronously.
			remove := cache.cache.Get(path).Value().remove
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			want := "done"
			switch scenario {
			case "edited":
				if err := os.WriteFile(path, []byte(want), 0600); err != nil {
					t.Fatal(err)
				}
				changed := info.ModTime().Add(-time.Minute)
				if err := os.Chtimes(path, changed, changed); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(want), 0600); err != nil {
					t.Fatal(err)
				}
			case "overridden", "empty override":
				req := httptest.NewRequest(http.MethodPost, url+"?override=true", http.NoBody)
				req.Header.Set("X-Auth", first.token)
				req.Header.Set("Upload-Length", "4")
				if scenario == "empty override" {
					req.Header.Set("Upload-Length", "0")
					want = ""
				}
				rec := httptest.NewRecorder()
				first.srv.Config.Handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusCreated {
					t.Fatalf("replacement POST status %d", rec.Code)
				}
				if want != "" {
					res, _ := first.patch(t, url, 0, []byte(want))
					res.Body.Close()
					if res.StatusCode != http.StatusNoContent {
						t.Fatalf("replacement PATCH status %d", res.StatusCode)
					}
					// A new generation can reuse the same inode, size and modification time.
					if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := remove(); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if scenario == "abandoned" || scenario == "rollback" {
				if !os.IsNotExist(err) {
					t.Fatal("abandoned partial upload not removed")
				}
			} else if err != nil || string(got) != want {
				t.Fatalf("delayed expiry changed a replacement file: %v", err)
			}
		})
	}
}

type pendingRemoval struct {
	UploadCache
	entered chan struct{}
	release chan struct{}
}

func (c *pendingRemoval) Complete(path string) error {
	close(c.entered)
	<-c.release
	return c.UploadCache.Complete(path)
}

func TestTusReplicaDeleteAndRecreate(t *testing.T) {
	scope := t.TempDir()
	cache := newMemoryUploadCache()
	t.Cleanup(cache.Close)
	delayed := &pendingRemoval{cache, make(chan struct{}), make(chan struct{})}
	first := tusReplica(t, scope, delayed)
	second := tusReplica(t, scope, cache)
	const name = "cancel.bin"
	url := first.create(t, name, 3)
	req := httptest.NewRequest(http.MethodDelete, url, http.NoBody)
	req.Header.Set("X-Auth", first.token)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		first.srv.Config.Handler.ServeHTTP(rec, req)
	}()
	select {
	case <-delayed.entered:
	case <-done:
		t.Fatalf("DELETE failed before cache cleanup: %d", rec.Code)
	}
	// Simulate a slow metadata store. A concurrent creation must not reuse
	// the pathname while the previous DELETE can still drop its registration.
	create := httptest.NewRequest(http.MethodPost, second.srv.URL+"/api/tus/"+name, http.NoBody)
	create.Header.Set("X-Auth", second.token)
	create.Header.Set("Upload-Length", "8")
	result := httptest.NewRecorder()
	second.srv.Config.Handler.ServeHTTP(result, create)
	close(delayed.release)
	<-done
	if result.Code != http.StatusConflict || rec.Code != http.StatusNoContent {
		t.Fatalf("concurrent create: %d; delete: %d", result.Code, rec.Code)
	}
	url = second.create(t, name, 8)
	res, _ := second.patch(t, url, 0, []byte("replaced"))
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Errorf("replacement upload: %d", res.StatusCode)
	}
}

// The child uses its own process-local state. An empty PATCH makes a real
// competing claim without changing file contents if the lock regresses.
func TestTusProcessExclusion(t *testing.T) {
	const env = "FILEBROWSER_TEST_TUS_CHILD"
	cache := newMemoryUploadCache()
	t.Cleanup(cache.Close)
	if os.Getenv(env) == "1" {
		scope, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := cache.Register(filepath.Join(scope, "shared.bin"), 8, nil); err != nil {
			t.Fatal(err)
		}
		child := tusReplica(t, scope, cache)
		res, _ := child.patch(t, child.srv.URL+"/api/tus/shared.bin", 0, nil)
		res.Body.Close()
		if res.StatusCode != http.StatusConflict {
			t.Fatalf("child PATCH status %d", res.StatusCode)
		}
		return
	}
	scope := t.TempDir()
	srv := tusReplica(t, scope, cache)
	url := srv.create(t, "shared.bin", 8)
	finish := srv.pausePatch(t, url, 0)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestTusProcessExclusion$", "-test.timeout=30s")
	cmd.Dir = scope
	cmd.Env = append(os.Environ(), env+"=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		if bytes.Contains(output, []byte("child PATCH status 204")) {
			t.Error("a second process entered the same upload")
		} else {
			t.Errorf("child process: %v", err)
		}
	}
	if status := finish("original"); status != http.StatusNoContent {
		t.Errorf("original PATCH returned %d", status)
	}
}
