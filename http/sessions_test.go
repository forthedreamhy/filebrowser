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

	"github.com/asdine/storm/v3"

	"github.com/filebrowser/filebrowser/v2/auth"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage/bolt"
	"github.com/filebrowser/filebrowser/v2/users"
)

func TestServerSessions(t *testing.T) {
	db, err := storm.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := bolt.NewStorage(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Settings.Save(&settings.Settings{Key: []byte(rand.Text()), AuthMethod: auth.MethodJSONAuth}); err != nil {
		t.Fatal(err)
	}
	if err := st.Auth.Save(&auth.JSONAuth{}); err != nil {
		t.Fatal(err)
	}
	password := rand.Text()
	hash, err := users.HashPwd(password)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []*users.User{
		{Username: "member", Scope: "/team-a", Password: hash},
		{Username: "admin", Password: hash, Perm: users.Permissions{Admin: true}},
	} {
		if err := st.Users.Save(u); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	for _, dir := range []string{"team-a", "team-b"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "report.txt"), []byte(dir), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := &settings.Server{Root: root, EnableExec: true, FollowExternalSymlinks: true}
	h, err := NewHandler(nil, nil, nil, st, server, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, url, token string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, url, bytes.NewReader(b))
		req.Header.Set("X-Auth", token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, url, rec.Code, want)
		}
		return rec
	}
	login := func(name string) string {
		t.Helper()
		return call("POST", "/api/login", "", signupBody{Username: name, Password: password}, 200).Body.String()
	}
	one, two, admin := login("member"), login("member"), login("admin")
	if one == two {
		t.Error("each login must start a distinct session")
	}
	renewed := call("POST", "/api/renew", one, nil, 200).Body.String()
	call("POST", "/api/logout", one, nil, 204)
	call("GET", "/api/users/1", one, nil, 401)
	call("POST", "/api/renew", renewed, nil, 401)
	call("GET", "/api/users/1", two, nil, 200)
	call("POST", "/api/users/1/revoke", two, nil, 403)
	call("POST", "/api/users/1/revoke", admin, nil, 204)
	call("GET", "/api/users/1", two, nil, 401)
	call("POST", "/api/users/999/revoke", admin, nil, 404)

	enabled := true
	call("PUT", "/api/settings", admin, settingsData{TeamIsolation: &enabled}, 200)
	// An older settings client omitting the field must not disable isolation.
	call("PUT", "/api/settings", admin, settingsData{}, 200)
	got, err := st.Settings.Get()
	if err != nil || !got.TeamIsolation {
		t.Fatal("team isolation not saved")
	}
	one = login("member")
	call("GET", "/api/users/2", one, nil, 403)
	call("GET", "/api/settings", one, nil, 403)
	call("GET", "/api/raw/report.txt", one, nil, 202)
	call("PUT", "/api/users/1", admin, modifyUserRequest{
		modifyRequest: modifyRequest{What: "user", Which: []string{"perm"}, CurrentPassword: password},
		Data:          &users.User{ID: 1, Perm: users.Permissions{Download: true}},
	}, 200)
	call("GET", "/api/users/1", one, nil, 401)
	one = login("member")
	if call("GET", "/api/raw/report.txt", one, nil, 200).Body.String() != "team-a" {
		t.Fatal("wrong initial team")
	}
	move := func(scope string, want int) {
		t.Helper()
		call("PUT", "/api/users/1", admin, modifyUserRequest{modifyRequest: modifyRequest{What: "user", Which: []string{"scope"}, CurrentPassword: password}, Data: &users.User{ID: 1, Scope: scope}}, want)
	}
	move("/", 400)
	call("GET", "/api/users/1", one, nil, 200)
	move("/team-b", 200)
	call("GET", "/api/users/1", one, nil, 401)
	req := httptest.NewRequest("GET", "/api/raw/report.txt", nil)
	req.AddCookie(&http.Cookie{Name: "auth", Value: one})
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, req)
	if recorder.Code != 401 {
		t.Error("revoked cookie still accepted")
	}
	one, two = login("member"), login("member")
	if call("GET", "/api/raw/report.txt", one, nil, 200).Body.String() != "team-b" {
		t.Fatal("wrong team after move")
	}
	if !server.EnableExec || !server.FollowExternalSymlinks {
		t.Fatal("shared server flags were changed")
	}
	update := func(field string, user *users.User, want int) *httptest.ResponseRecorder {
		t.Helper()
		return call("PUT", "/api/users/1", one, modifyUserRequest{
			modifyRequest: modifyRequest{What: "user", Which: []string{field}, CurrentPassword: password},
			Data:          user,
		}, want)
	}
	update("scope", &users.User{ID: 1, Scope: "/team-b"}, 403)
	update("locale", &users.User{ID: 1, Locale: "zh-cn"}, 200)
	call("GET", "/api/users/1", two, nil, 200)
	rec := update("password", &users.User{ID: 1, Password: rand.Text()}, 200)
	if rec.Header().Get("X-Session-Revoked") != "true" {
		t.Error("password change must signal revocation")
	}
	call("GET", "/api/users/1", one, nil, 401)
	call("POST", "/api/renew", two, nil, 401)
	call("GET", "/api/users/2", admin, nil, 200)
	call("POST", "/api/users/2/revoke", admin, nil, 204)
	call("GET", "/api/users/2", admin, nil, 401)
}
