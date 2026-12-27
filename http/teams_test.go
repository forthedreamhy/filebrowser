package fbhttp

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/asdine/storm/v3"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/storage/bolt"
	"github.com/filebrowser/filebrowser/v2/users"
)

func TestTeamManagement(t *testing.T) {
	db, err := storm.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := bolt.NewStorage(db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &settings.Settings{Key: []byte(rand.Text())}
	if err := st.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	admin := &users.User{Username: "admin", Password: rand.Text(), Perm: users.Permissions{Admin: true}}
	member := &users.User{Username: "member", Password: rand.Text(), Scope: "/home"}
	for _, u := range []*users.User{admin, member} {
		if err := st.Users.Save(u); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	for _, dir := range []string{"home", "work"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "work", "note.txt")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := NewHandler(nil, nil, nil, st, &settings.Server{Root: root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, token string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/teams"+path, bytes.NewReader(raw))
		req.Header.Set("X-Auth", token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, req.URL.Path, rec.Code, want)
		}
		return rec
	}
	token := signUserToken(t, st, admin.ID, cfg.Key)
	team := storage.Team{Name: "Work", Scope: "/work", Members: []storage.TeamMember{{UserID: member.ID, ReadOnly: true}}}
	call("POST", "", token, team, 403)
	cfg.TeamIsolation = true
	if err := st.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	token = signUserToken(t, st, admin.ID, cfg.Key)
	nonAdmin := signUserToken(t, st, member.ID, cfg.Key)
	call("GET", "", nonAdmin, nil, 403)
	call("POST", "", nonAdmin, team, 403)
	call("PUT", "/1", nonAdmin, team, 403)
	call("DELETE", "/1", nonAdmin, nil, 403)
	for _, scope := range []string{"/", "/missing", "/work/note.txt"} {
		call("POST", "", token, storage.Team{Name: "Bad", Scope: scope}, 400)
	}
	if _, err := os.Stat(filepath.Join(root, "missing")); !os.IsNotExist(err) {
		t.Fatal("team creation must not create a missing directory")
	}
	if got := call("GET", "", token, nil, 200).Body.String(); got != "[]" {
		t.Fatal("expected an empty team list")
	}
	rec := call("POST", "", token, team, 200)
	var saved storage.Team
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || saved.ID == 0 {
		t.Fatal("create did not return the assigned team ID")
	}
	path := "/" + strconv.FormatUint(uint64(saved.ID), 10)
	if len(saved.Members) != 1 || saved.Members[0] != team.Members[0] {
		t.Fatal("team member or read-only access changed on creation")
	}
	call("POST", "", token, team, 409)
	call("POST", "", token, saved, 400)
	call("PUT", path, token, team, 400)
	saved.Name = "Shared work"
	saved.Members = append(saved.Members, storage.TeamMember{UserID: admin.ID})
	rec = call("PUT", path, token, saved, 200)
	if rec.Header().Get("X-Session-Revoked") != "true" || rec.Header().Get("X-Renew-Token") != "false" {
		t.Fatal("adding the requesting admin must signal session revocation")
	}
	call("GET", "", token, nil, 401)
	token = signUserToken(t, st, admin.ID, cfg.Key)
	var list []storage.Team
	if err := json.Unmarshal(call("GET", "", token, nil, 200).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != saved.Name || len(list[0].Members) != 2 {
		t.Fatal("team changes were not persisted")
	}
	if rec := call("PUT", path, token, saved, 200); rec.Header().Get("X-Session-Revoked") != "" {
		t.Fatal("saving an unchanged team must preserve the session")
	}
	if rec := call("DELETE", path, token, nil, 204); rec.Header().Get("X-Session-Revoked") != "true" {
		t.Fatal("deleting the requesting admin's team must signal session revocation")
	}
	token = signUserToken(t, st, admin.ID, cfg.Key)
	call("PUT", path, token, saved, 404)
	if got := call("GET", "", token, nil, 200).Body.String(); got != "[]" {
		t.Fatal("deleted team still listed")
	}
	if contents, err := os.ReadFile(file); err != nil || string(contents) != "keep" {
		t.Fatal("removing a team changed its files")
	}
}
