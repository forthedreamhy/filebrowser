package fbhttp

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asdine/storm/v3"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/share"
	"github.com/filebrowser/filebrowser/v2/storage/bolt"
	"github.com/filebrowser/filebrowser/v2/users"
)

func TestPublicShareBoundToOwnerScope(t *testing.T) {
	root := t.TempDir()
	for _, team := range []string{"team-a", "team-b"} {
		if err := os.Mkdir(filepath.Join(root, team), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, team, "note.txt"), []byte(team), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := storm.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := bolt.NewStorage(db)
	if err != nil {
		t.Fatal(err)
	}
	key := []byte(rand.Text())
	if err := st.Settings.Save(&settings.Settings{Key: key}); err != nil {
		t.Fatal(err)
	}
	perm := users.Permissions{Share: true, Download: true}
	owner := &users.User{Username: "u", Password: rand.Text(), Scope: "/team-a", Perm: perm}
	if err := st.Users.Save(owner); err != nil {
		t.Fatal(err)
	}
	legacy := &share.Link{Hash: rand.Text(), Path: "/note.txt", UserID: owner.ID}
	if err := st.Share.Save(legacy); err != nil {
		t.Fatal(err)
	}
	server := &settings.Server{Root: root}
	req := httptest.NewRequest(http.MethodPost, "/note.txt", strings.NewReader("{}"))
	req.Header.Set("X-Auth", signToken(t, st, key))
	rec := httptest.NewRecorder()
	handle(sharePostHandler, "", st, server).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("creating share returned %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"ownerScope"`) {
		t.Error("response includes the share owner's scope")
	}
	var created shareResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		scope string
		want  int
	}{
		{"/team-a", http.StatusOK},
		{"/team-b", http.StatusForbidden},
		{"/team-c", http.StatusForbidden},
		{"team-a/", http.StatusOK},
	} {
		owner.Scope = tc.scope
		if err := st.Users.Update(owner, "Scope"); err != nil {
			t.Fatal(err)
		}
		signed := signToken(t, st, key)
		for url, handler := range map[string]handleFunc{"/api/shares": shareListHandler, "/note.txt": shareGetsHandler} {
			req := httptest.NewRequest(http.MethodGet, url, nil)
			req.Header.Set("X-Auth", signed)
			rec := httptest.NewRecorder()
			handle(handler, "", st, server).ServeHTTP(rec, req)
			var links []shareResponse
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &links) != nil {
				t.Fatal("listing shares failed")
			}
			want := 2
			if tc.want == http.StatusForbidden {
				want = 0
			}
			if len(links) != want {
				t.Errorf("listed %d shares in %s, want %d", len(links), tc.scope, want)
			}
		}
		for _, hash := range []string{created.Hash, legacy.Hash} {
			for name, handler := range map[string]handleFunc{"share": publicShareHandler, "dl": publicDlHandler} {
				prefix := "/api/public/" + name + "/"
				rec := httptest.NewRecorder()
				handle(handler, prefix, st, server).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, prefix+hash, nil))
				if rec.Code != tc.want {
					t.Errorf("%s in %s returned %d, want %d", name, tc.scope, rec.Code, tc.want)
				}
			}
		}
	}
}
