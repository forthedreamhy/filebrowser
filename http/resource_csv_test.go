package fbhttp

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
	"github.com/spf13/afero"
)

func TestDocumentPreviewMetadata(t *testing.T) {
	root := t.TempDir()
	const document = "<html><body>中文文档</body></html>"
	if err := os.WriteFile(filepath.Join(root, "note.doc"), []byte(document), 0600); err != nil {
		t.Fatal(err)
	}
	key := []byte(rand.Text())
	st := scopedUserStorage(t, root, users.Permissions{Download: true}, key)
	handler := handle(resourceGetHandler, "", st, &settings.Server{})
	token := signToken(t, st, key)
	for header, want := range map[string]string{"": document, "metadata": ""} {
		req := httptest.NewRequest(http.MethodGet, "/note.doc", nil)
		req.Header.Set("X-Auth", token)
		req.Header.Set("X-Preview", header)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var file files.FileInfo
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &file) != nil || file.Size != int64(len(document)) || file.Content != want {
			t.Errorf("X-Preview=%q returned status %d and %d bytes of document content", header, rec.Code, len(file.Content))
		}
	}
}

func TestCSVPreview(t *testing.T) {
	root := t.TempDir()
	// GBK-encoded 中文 must reach the browser without UTF-8 conversion.
	data := []byte("name,price\r\n\xd6\xd0\xce\xc4,3\r\n")
	if err := os.WriteFile(filepath.Join(root, "small.CSV"), data, 0600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(root, "large.csv")
	if err := os.WriteFile(big, data, 0600); err != nil {
		t.Fatal(err)
	}
	const size = 5*1024*1024 + 1
	if err := os.Truncate(big, size); err != nil {
		t.Fatal(err)
	}
	for _, modify := range []bool{true, false} {
		key := []byte(rand.Text())
		st := scopedUserStorage(t, root, users.Permissions{Download: true, Modify: modify}, key)
		handler := handle(resourceGetHandler, "", st, &settings.Server{})
		token := signToken(t, st, key)
		get := func(name string, preview bool) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodGet, "/"+name, nil)
			r.Header.Set("X-Auth", token)
			r.Header.Set("X-Encoding", "true")
			if preview {
				r.Header.Set("X-Preview", "csv")
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if rec.Code != 200 {
				t.Fatal(rec.Code)
			}
			return rec
		}
		rec := get("large.csv", true)
		var meta files.FileInfo
		if rec.Body.Len() > 2048 || json.Unmarshal(rec.Body.Bytes(), &meta) != nil || meta.Size != size || meta.Content != "" {
			t.Errorf("oversized preview returned %d bytes instead of metadata", rec.Body.Len())
		}
		rec = get("small.CSV", true)
		if !bytes.Equal(rec.Body.Bytes(), data) || rec.Header().Get("Content-Type") != "application/octet-stream" {
			t.Errorf("raw bytes not preserved (modify=%v)", modify)
		}
		if modify && get("large.csv", false).Body.Len() != size {
			t.Error("preview limit applied to original text request")
		}
	}
}

// Metadata describes the original file, but by the time it is opened the
// path refers to a replacement.
type replacedCSVFS struct{ afero.Fs }

func (fs replacedCSVFS) Open(string) (afero.File, error) {
	return fs.Fs.Open("/replacement.csv")
}

func TestCSVPreviewSizeChanged(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "original.csv"), []byte("a,b\n1,2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	key := []byte(rand.Text())
	st := scopedUserStorage(t, root, users.Permissions{Download: true}, key)
	user := st.Users.(*customFSUser)
	user.fs, user.followExternal = replacedCSVFS{user.fs}, true
	handler := handle(resourceGetHandler, "", st, &settings.Server{})
	token := signToken(t, st, key)
	for _, data := range []string{"a,b\n", "a,b\n1,2\n3,4\n"} {
		if err := os.WriteFile(filepath.Join(root, "replacement.csv"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/original.csv", nil)
		r.Header.Set("X-Auth", token)
		r.Header.Set("X-Encoding", "true")
		r.Header.Set("X-Preview", "csv")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != http.StatusConflict {
			t.Errorf("replacement size %d: got status %d with %d bytes, want 409", len(data), rec.Code, rec.Body.Len())
		}
	}
}
