package fbhttp

import (
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asdine/storm/v3"

	"github.com/filebrowser/filebrowser/v2/diskcache"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/storage/bolt"
	"github.com/filebrowser/filebrowser/v2/users"
)

func TestTeamSwitchAndPermissions(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := storm.Open(filepath.Join(t.TempDir(), "db"))
	must(err)
	t.Cleanup(func() { _ = db.Close() })
	st, err := bolt.NewStorage(db)
	must(err)
	key := []byte(rand.Text())
	must(st.Settings.Save(&settings.Settings{Key: key, TeamIsolation: true}))
	root := t.TempDir()
	for _, dir := range []string{"home", "project-a", "project-b", "private"} {
		must(os.Mkdir(filepath.Join(root, dir), 0700))
		must(os.WriteFile(filepath.Join(root, dir, "note.txt"), []byte(dir), 0600))
	}
	member := &users.User{Username: "member", Password: rand.Text(), Scope: "/home",
		Perm: users.Permissions{Download: true, Create: true, Modify: true, Delete: true, Share: true}}
	must(st.Users.Save(member))
	a := &storage.Team{Name: "A", Scope: "/project-a", Members: []storage.TeamMember{{UserID: member.ID}}}
	b := &storage.Team{Name: "B", Scope: "/project-b", Members: []storage.TeamMember{{UserID: member.ID, ReadOnly: true}}}
	must(st.Teams.Save(a))
	must(st.Teams.Save(b))
	must(st.Teams.Save(&storage.Team{Name: "Other", Scope: "/private"}))
	h, err := NewHandler(nil, diskcache.NewNoOp(), nil, st, &settings.Server{Root: root}, nil)
	must(err)
	call := func(method, url, token string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader("{}"))
		req.Header.Set("X-Auth", token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s status %d, want %d", method, rec.Code, want)
		}
		return rec.Body.String()
	}
	checkFile := func(token, want string) {
		t.Helper()
		if call("GET", "/api/raw/note.txt", token, 200) != want {
			t.Fatal("wrong workspace")
		}
	}
	home := signToken(t, st, key)
	otherDevice := signToken(t, st, key)
	choices := call("GET", "/api/teams/mine", home, 200)
	if strings.Contains(choices, "Other") || strings.Contains(choices, "project-") || strings.Contains(choices, "members") ||
		!strings.Contains(choices, `"readOnly":true`) || !strings.Contains(choices, `"readOnly":false`) {
		t.Fatal("incorrect visible teams")
	}
	call("GET", "/api/teams", home, 403)
	call("POST", "/api/teams/3/switch", home, 403)
	checkFile(home, "home")
	audit := captureAudit(t)
	first := call("POST", "/api/teams/1/switch", home, 200)
	if event := readAudit(t, audit, home); event.Event != "team.switch" || event.TargetTeamID != a.ID || event.UserID != member.ID || event.Result != "success" {
		t.Fatal("missing team switch audit")
	}
	call("POST", "/api/renew", home, 401)
	checkFile(first, "project-a")
	checkFile(otherDevice, "home")
	audit.Reset()
	call("POST", "/api/resources/new.txt", first, 200)
	if event := readAudit(t, audit, first); event.TeamID != a.ID || event.Event != "file.upload" || event.Name != "new.txt" {
		t.Fatal("missing team upload audit")
	}
	if _, err := os.Stat(filepath.Join(root, "project-a", "new.txt")); err != nil {
		t.Fatal("upload did not reach team directory")
	}
	if _, err := os.Stat(filepath.Join(root, "home", "new.txt")); !os.IsNotExist(err) {
		t.Fatal("upload changed personal files")
	}
	var link shareResponse
	must(json.Unmarshal([]byte(call("POST", "/api/share/note.txt", first, 200)), &link))
	public := "/api/public/dl/" + link.Hash
	if call("GET", public, "", 200) != "project-a" {
		t.Fatal("public share switched roots")
	}
	second := call("POST", "/api/teams/2/switch", first, 200)
	call("GET", "/api/raw/note.txt", first, 401)
	second = call("POST", "/api/renew", second, 200)
	checkFile(second, "project-b")
	call("POST", "/api/resources/new.txt", second, 403)
	call("PUT", "/api/resources/note.txt", second, 403)
	call("DELETE", "/api/resources/note.txt", second, 403)
	call("POST", "/api/share/note.txt", second, 403)
	checkFile(second, "project-b")
	home = call("POST", "/api/teams/0/switch", second, 200)
	checkFile(home, "home")
	if links := call("GET", "/api/shares", home, 200); strings.Contains(links, link.Hash) {
		t.Fatal("team share in personal workspace")
	}
	call("DELETE", "/api/share/"+link.Hash, home, 403)
	if call("GET", public, "", 200) != "project-a" {
		t.Fatal("switch affected public share")
	}
	a.Members = nil
	must(st.Teams.Save(a))
	call("GET", public, "", 403)
	call("GET", "/api/users/1", home, 401)
	call("GET", "/api/users/1", otherDevice, 401)
}
