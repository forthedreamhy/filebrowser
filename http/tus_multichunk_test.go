package fbhttp

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

// newTusTestServer mounts the TUS handlers behind a real HTTP server, under the
// same "/api/tus" prefix used in production, so tests exercise connection
// handling and header round-tripping instead of a bare ResponseRecorder.
func newTusTestServer(t *testing.T, st *storage.Storage, cache UploadCache) *httptest.Server {
	t.Helper()

	server := &settings.Server{}
	post := handle(tusPostHandler(cache), "/api/tus", st, server)
	head := handle(tusHeadHandler(cache), "/api/tus", st, server)
	patch := handle(tusPatchHandler(cache), "/api/tus", st, server)
	remove := handle(tusDeleteHandler(cache), "/api/tus", st, server)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/tus/", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			post.ServeHTTP(w, r)
		case http.MethodHead, http.MethodGet:
			head.ServeHTTP(w, r)
		case http.MethodPatch:
			patch.ServeHTTP(w, r)
		case http.MethodDelete:
			remove.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// tusTestFixture wires a scoped user, an upload cache and a live server.
type tusTestFixture struct {
	srv    *httptest.Server
	client *http.Client
	token  string
	scope  string
}

func newTusTestFixture(t *testing.T) *tusTestFixture {
	t.Helper()

	root := t.TempDir()
	userScope := filepath.Join(root, "user")
	if err := os.MkdirAll(userScope, 0o755); err != nil {
		t.Fatal(err)
	}

	key := []byte("test-signing-key")
	perm := users.Permissions{Create: true, Modify: true}
	st := scopedUserStorage(t, userScope, perm, key)

	cache := newMemoryUploadCache()
	t.Cleanup(cache.Close)

	srv := newTusTestServer(t, st, cache)
	return &tusTestFixture{
		srv:    srv,
		client: srv.Client(),
		token:  signToken(t, st, key),
		scope:  userScope,
	}
}

// create sends the TUS creation request and returns the absolute upload URL.
func (f *tusTestFixture) create(t *testing.T, name string, length int) string {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, f.srv.URL+"/api/tus/"+name+"?override=false", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Auth", f.token)
	req.Header.Set("Upload-Length", strconv.Itoa(length))

	res, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("POST create: %v", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("POST create: status %d body %q", res.StatusCode, body)
	}
	location := res.Header.Get("Location")
	if location == "" {
		t.Fatal("POST create: missing Location header")
	}
	return f.srv.URL + location
}

// patch sends one chunk and reports the response plus whether the underlying
// connection was reused from the pool.
func (f *tusTestFixture) patch(t *testing.T, url string, offset int, chunk []byte) (*http.Response, bool) {
	t.Helper()
	return f.patchReader(t, url, offset, bytes.NewReader(chunk))
}

func (f *tusTestFixture) patchReader(t *testing.T, url string, offset int, body io.Reader) (*http.Response, bool) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPatch, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Auth", f.token)
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	req.Header.Set("Upload-Offset", strconv.Itoa(offset))

	var reused bool
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused },
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))

	res, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("PATCH at offset %d: %v", offset, err)
	}
	return res, reused
}

func testPayload(size int) []byte {
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	return payload
}

// A file larger than the chunk size must upload across several PATCH requests
// over a single reused connection, exactly as the web UI drives it. Each chunk
// has to be acknowledged with 204 and the new Upload-Offset, and the resulting
// file must be byte-identical to the source.
func TestTusMultiChunkUpload(t *testing.T) {
	const chunkSize = 64 * 1024
	const fileSize = chunkSize*3 + 1234

	f := newTusTestFixture(t)
	payload := testPayload(fileSize)
	uploadURL := f.create(t, "movie.bin", fileSize)

	for offset := 0; offset < fileSize; {
		end := min(offset+chunkSize, fileSize)

		res, _ := f.patch(t, uploadURL, offset, payload[offset:end])
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()

		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("PATCH at offset %d: status %d body %q", offset, res.StatusCode, body)
		}
		if got, want := res.Header.Get("Upload-Offset"), strconv.Itoa(end); got != want {
			t.Fatalf("PATCH at offset %d: Upload-Offset = %q, want %q", offset, got, want)
		}

		offset = end
	}

	got, err := os.ReadFile(filepath.Join(f.scope, "movie.bin"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("uploaded file differs from source (got %d bytes, want %d)", len(got), len(payload))
	}
}

// Between chunks a client may re-synchronise with a HEAD request. It must
// report the bytes already on disk plus the declared total, so the client can
// resume from the right offset.
func TestTusHeadReportsOffsetBetweenChunks(t *testing.T) {
	const chunkSize = 32 * 1024
	const fileSize = chunkSize * 2

	f := newTusTestFixture(t)
	payload := testPayload(fileSize)
	uploadURL := f.create(t, "resume.bin", fileSize)

	res, _ := f.patch(t, uploadURL, 0, payload[:chunkSize])
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("first PATCH: status %d", res.StatusCode)
	}

	req, err := http.NewRequest(http.MethodHead, uploadURL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Auth", f.token)

	headRes, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	defer headRes.Body.Close()

	if headRes.StatusCode != http.StatusOK {
		t.Fatalf("HEAD: status %d", headRes.StatusCode)
	}
	if got, want := headRes.Header.Get("Upload-Offset"), strconv.Itoa(chunkSize); got != want {
		t.Fatalf("HEAD Upload-Offset = %q, want %q", got, want)
	}
	if got, want := headRes.Header.Get("Upload-Length"), strconv.Itoa(fileSize); got != want {
		t.Fatalf("HEAD Upload-Length = %q, want %q", got, want)
	}
}

// A PATCH that the handler rejects before reading the body must still leave the
// connection usable. Go abandons draining an unread request body after 256 KiB
// and then closes the socket, which turns a plain 409 into an opaque transport
// error for the client and stalls the upload. Rejecting a chunk-sized body must
// not cost the connection.
func TestTusPatchRejectionKeepsConnectionUsable(t *testing.T) {
	const chunkSize = 1024 * 1024
	const fileSize = chunkSize * 2

	f := newTusTestFixture(t)
	payload := testPayload(fileSize)
	uploadURL := f.create(t, "conflict.bin", fileSize)

	// Land the first chunk so the file size no longer matches offset 0.
	res, _ := f.patch(t, uploadURL, 0, payload[:chunkSize])
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("first PATCH: status %d", res.StatusCode)
	}

	// Replaying offset 0 with a full chunk must be answered with a real 409.
	res, _ = f.patch(t, uploadURL, 0, payload[:chunkSize])
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale-offset PATCH: status %d body %q, want 409", res.StatusCode, body)
	}

	// And the connection must survive it, so the client's next attempt is not
	// reported as a network failure.
	res, reused := f.patch(t, uploadURL, chunkSize, payload[chunkSize:])
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("PATCH after rejection: status %d body %q", res.StatusCode, body)
	}
	if !reused {
		t.Fatal("connection was dropped by the rejected PATCH instead of being reused")
	}

	got, err := os.ReadFile(filepath.Join(f.scope, "conflict.bin"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("uploaded file differs from source (got %d bytes, want %d)", len(got), len(payload))
	}
}

// Same requirement for a rejection raised once the write is already underway:
// an over-length body is refused after part of it has been read, and the rest
// still has to be drained for the answer to survive.
func TestTusOverLengthPatchKeepsConnectionUsable(t *testing.T) {
	const declared = 1024

	f := newTusTestFixture(t)
	payload := testPayload(4 << 20)
	uploadURL := f.create(t, "toolong.bin", declared)

	res, _ := f.patch(t, uploadURL, 0, payload)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("over-length PATCH: status %d body %q, want 413", res.StatusCode, body)
	}

	res, reused := f.patch(t, uploadURL, 0, payload[:declared])
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("PATCH after rejection: status %d body %q", res.StatusCode, body)
	}
	if !reused {
		t.Fatal("connection was dropped by the over-length PATCH instead of being reused")
	}
}

func TestTusStreamedOverLengthPatchResumes(t *testing.T) {
	f := newTusTestFixture(t)
	const name = "streamed.bin"
	const offset = 512
	payload := testPayload(1024)
	url := f.create(t, name, len(payload))
	res, _ := f.patch(t, url, 0, payload[:offset])
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("first PATCH status %d", res.StatusCode)
	}

	// Hide the body length from the transport to exercise chunked transfer,
	// where only the streaming bound can detect an overlong PATCH.
	chunk := bytes.Repeat([]byte{0xff}, 1<<20)
	res, _ = f.patchReader(t, url, offset, io.LimitReader(bytes.NewReader(chunk), int64(len(chunk))))
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("streamed PATCH status %d, want 413", res.StatusCode)
	}
	path := filepath.Join(f.scope, name)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, payload[:offset]) {
		t.Fatalf("rejected chunk changed original prefix: size=%d err=%v", len(got), err)
	}

	req, err := http.NewRequest(http.MethodHead, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Auth", f.token)
	var headReused bool
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { headReused = info.Reused }}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	res, err = f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !headReused {
		t.Fatal("HEAD did not reuse the connection after a rejected streamed PATCH")
	}
	if res.StatusCode != http.StatusOK || res.Header.Get("Upload-Offset") != strconv.Itoa(offset) || res.Header.Get("Upload-Length") != strconv.Itoa(len(payload)) {
		t.Fatalf("HEAD status %d, offset %s, length %s", res.StatusCode, res.Header.Get("Upload-Offset"), res.Header.Get("Upload-Length"))
	}
	res, reused := f.patch(t, url, offset, payload[offset:])
	res.Body.Close()
	if !reused || res.StatusCode != http.StatusNoContent || res.Header.Get("Upload-Offset") != strconv.Itoa(len(payload)) {
		t.Fatalf("resume status %d, reused %t, offset %s", res.StatusCode, reused, res.Header.Get("Upload-Offset"))
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("resumed file mismatch: size=%d err=%v", len(got), err)
	}
}

// pausePatch waits until the server is reading a PATCH body, holding any
// upload locks. The returned function sends the body and waits for release.
func (f *tusTestFixture) pausePatch(t *testing.T, url string, offset int) func(string) int {
	t.Helper()
	reader, writer := io.Pipe()
	req := httptest.NewRequest(http.MethodPatch, url, reader)
	req.Header.Set("X-Auth", f.token)
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	req.Header.Set("Upload-Offset", strconv.Itoa(offset))
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	t.Cleanup(func() {
		writer.Close()
		<-done
	})
	go func() {
		defer close(done)
		defer reader.Close()
		f.srv.Config.Handler.ServeHTTP(rec, req)
	}()
	// Wait until the first handler reads its body, before it writes any data.
	if _, err := writer.Write(nil); err != nil {
		t.Fatal(err)
	}
	return func(body string) int {
		t.Helper()
		if _, err := io.WriteString(writer, body); err != nil {
			t.Fatal(err)
		}
		writer.Close()
		<-done
		return rec.Code
	}
}

func TestTusPatchRejectsConcurrentWriter(t *testing.T) {
	f := newTusTestFixture(t)
	url := f.create(t, "concurrent.bin", 8)
	finish := f.pausePatch(t, url, 0)
	res, _ := f.patch(t, url, 0, []byte("other"))
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Errorf("concurrent PATCH status %d, want 409", res.StatusCode)
	}
	if status := finish("original"); status != http.StatusNoContent {
		t.Fatalf("first PATCH status %d", status)
	}
	if got, err := os.ReadFile(filepath.Join(f.scope, "concurrent.bin")); err != nil || string(got) != "original" {
		t.Fatalf("concurrent PATCH corrupted the file: size=%d err=%v", len(got), err)
	}
}
