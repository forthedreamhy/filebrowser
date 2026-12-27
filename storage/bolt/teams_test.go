package bolt

import (
	"crypto/rand"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/asdine/storm/v3"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

func TestTeamIsolation(t *testing.T) {
	db, err := storm.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := NewStorage(db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &settings.Settings{Key: []byte(rand.Text())}
	if err := st.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	account := func(scope string, admin bool) *users.User {
		return &users.User{Username: rand.Text(), Password: rand.Text(), Scope: scope, Perm: users.Permissions{Admin: admin}}
	}
	admin, member := account("/", true), account(".", false)
	for _, u := range []*users.User{admin, member} {
		if err := st.Users.Save(u); err != nil {
			t.Fatal(err)
		}
	}
	cfg.TeamIsolation = true
	if err := st.Settings.Save(cfg); !errors.Is(err, fberrors.ErrTeamScope) {
		t.Fatalf("accepted root member: %v", err)
	}
	if got, err := st.Settings.Get(); err != nil || got.TeamIsolation {
		t.Fatal("failed activation changed settings")
	}
	member.Scope = "/teams/a"
	if err := st.Users.Update(member, "Scope"); err != nil {
		t.Fatal(err)
	}
	if err := st.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"/teams/ab", "/teams/b", "teams/c/"} {
		if err := st.Users.Save(account(scope, false)); err != nil {
			t.Fatalf("valid scope %q: %v", scope, err)
		}
	}
	if err := st.Users.SaveProvisioned(account("/teams/c", false), true); !errors.Is(err, fberrors.ErrExist) {
		t.Error("automatic provisioning joined an existing team")
	}
	for _, scope := range []string{"", "/", "/teams", "teams/a/", "/teams/A", "/teams/a/docs", "/teams/a/../c", "/teams\\b\\child"} {
		if err := st.Users.Save(account(scope, false)); !errors.Is(err, fberrors.ErrTeamScope) {
			t.Errorf("accepted scope %q: %v", scope, err)
		}
	}
	member.Scope = "/teams/b/docs"
	if err := st.Users.Update(member, "Scope"); !errors.Is(err, fberrors.ErrTeamScope) {
		t.Fatal("nested scope accepted")
	}
	got, err := st.Users.Get("", false, member.ID)
	if err != nil || got.Scope != "/teams/a" {
		t.Fatal("failed move changed scope")
	}
	admin.Perm.Admin = false
	if err := st.Users.Update(admin, "Perm"); !errors.Is(err, fberrors.ErrTeamScope) {
		t.Fatal("demotion to root member accepted")
	}
	cfg.Signup = true
	if err := st.Settings.Save(cfg); !errors.Is(err, fberrors.ErrTeamScope) {
		t.Fatal("shared signup allowed")
	}
}

func TestTeamStorage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "db")
	st, closeDB := openSessionDB(t, file)
	cfg := &settings.Settings{Key: []byte(rand.Text())}
	team := &storage.Team{Name: " Design ", Scope: "groups/design/"}
	if st.Settings.Save(cfg) != nil || !errors.Is(st.Teams.Save(team), fberrors.ErrTeamScope) {
		t.Fatal("team changes require isolation")
	}
	cfg.TeamIsolation = true
	if st.Settings.Save(cfg) != nil {
		t.Fatal("enable team isolation")
	}

	user := &users.User{Username: rand.Text(), Password: rand.Text(), Scope: "/home/a"}
	admin := &users.User{Username: rand.Text(), Password: rand.Text(), Scope: "/", Perm: users.Permissions{Admin: true}}
	if st.Users.Save(user) != nil || st.Users.Save(admin) != nil {
		t.Fatal("save test users")
	}
	member := storage.TeamMember{UserID: user.ID, ReadOnly: true}
	team.Members = []storage.TeamMember{member, {UserID: admin.ID}}
	if st.Teams.Save(team) != nil || team.Name != "Design" || team.Scope != "/groups/design" || team.ID == 0 {
		t.Fatal("create team with canonical scope and generated ID")
	}
	for _, tc := range []struct {
		team storage.Team
		want error
	}{
		{storage.Team{Name: "  ", Scope: "/free"}, fberrors.ErrInvalidTeam},
		{storage.Team{Name: "design", Scope: "/free"}, fberrors.ErrExist},
		{storage.Team{Name: "Test", Scope: "/free", Members: []storage.TeamMember{member, member}}, fberrors.ErrInvalidTeam},
		{storage.Team{Name: "Test", Scope: "/free", Members: []storage.TeamMember{{UserID: 999}}}, fberrors.ErrInvalidTeam},
	} {
		if !errors.Is(st.Teams.Save(&tc.team), tc.want) || tc.team.ID != 0 {
			t.Fatal("invalid team was not rolled back")
		}
	}
	for _, scope := range []string{"/", "/home/a", "/home", "/home/A/docs", "/groups/design", "/groups", "/groups/Design/docs"} {
		if !errors.Is(st.Teams.Save(&storage.Team{Name: "Test", Scope: scope}), fberrors.ErrTeamScope) {
			t.Errorf("accepted overlapping or root scope %q", scope)
		}
	}
	if !errors.Is(st.Users.Update(&users.User{ID: user.ID, Scope: "/groups/design/child"}, "Scope"), fberrors.ErrTeamScope) {
		t.Fatal("personal root must not overlap a team")
	}
	cfg.TeamIsolation = false
	if !errors.Is(st.Settings.Save(cfg), fberrors.ErrTeamScope) {
		t.Fatal("disabled isolation with a configured team")
	}
	other := &storage.Team{Name: "Review", Scope: "/groups/review", Members: []storage.TeamMember{member}}
	if st.Teams.Save(other) != nil {
		t.Fatal("a user should be able to join multiple teams")
	}
	closeDB()
	st, _ = openSessionDB(t, file)
	if teams, err := st.Teams.List(); err != nil || len(teams) != 2 {
		t.Fatal("unexpected team list after reopening database")
	}
	if st.Users.Delete(user.ID) != nil {
		t.Fatal("delete team member")
	}
	first, err := st.Teams.Get(team.ID)
	if err != nil || len(first.Members) != 1 || first.Members[0].UserID != admin.ID {
		t.Fatal("deletion must preserve other members")
	}
	second, err := st.Teams.Get(other.ID)
	if err != nil || len(second.Members) != 0 {
		t.Fatal("deletion must remove all memberships but retain empty teams")
	}
	if st.Teams.Delete(team.ID) != nil || st.Teams.Delete(other.ID) != nil || !errors.Is(st.Teams.Save(other), fberrors.ErrNotExist) {
		t.Fatal("deleted team IDs cannot be reused for updates")
	}
	replacement := &storage.Team{Name: other.Name, Scope: other.Scope}
	if st.Teams.Save(replacement) != nil || replacement.ID <= other.ID {
		t.Fatal("empty team must receive a fresh ID")
	}
	if st.Teams.Delete(replacement.ID) != nil || st.Settings.Save(cfg) != nil {
		t.Fatal("should be able to disable isolation after removing all teams")
	}
}

func TestTeamChangeRevokesSessions(t *testing.T) {
	st, _ := openSessionDB(t, filepath.Join(t.TempDir(), "db"))
	if st.Settings.Save(&settings.Settings{Key: []byte(rand.Text()), TeamIsolation: true}) != nil {
		t.Fatal("enable isolation")
	}
	member := &users.User{Username: rand.Text(), Password: rand.Text(), Scope: "/a"}
	other := &users.User{Username: rand.Text(), Password: rand.Text(), Scope: "/b"}
	if st.Users.Save(member) != nil || st.Users.Save(other) != nil {
		t.Fatal("save team members")
	}
	start := func(u *users.User) storage.Session {
		t.Helper()
		session, err := st.Sessions.Start(u, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal("start session")
		}
		return session
	}
	one, two := start(member), start(other)
	team := &storage.Team{Name: rand.Text(), Scope: "/work", Members: []storage.TeamMember{{UserID: member.ID}}}
	if st.Teams.Save(team) != nil {
		t.Fatal("create team")
	}
	checkSession(t, st, member.ID, one, false)
	checkSession(t, st, other.ID, two, true)
	one = start(member)
	if st.Teams.Save(team) != nil {
		t.Fatal("save unchanged team")
	}
	checkSession(t, st, member.ID, one, true)
	team.Members[0].ReadOnly = true
	if st.Teams.Save(team) != nil {
		t.Fatal("change member permissions")
	}
	checkSession(t, st, member.ID, one, false)
	one = start(member)
	team.Scope = "/a"
	if !errors.Is(st.Teams.Save(team), fberrors.ErrTeamScope) {
		t.Fatal("expected scope conflict")
	}
	checkSession(t, st, member.ID, one, true)
	team.Scope = "/work"
	team.Members = []storage.TeamMember{{UserID: other.ID, ReadOnly: true}}
	if st.Teams.Save(team) != nil {
		t.Fatal("update members")
	}
	checkSession(t, st, member.ID, one, false)
	checkSession(t, st, other.ID, two, false)
	two = start(other)
	team.Members = append(team.Members, storage.TeamMember{UserID: member.ID})
	if st.Teams.Save(team) != nil {
		t.Fatal("add another member")
	}
	checkSession(t, st, other.ID, two, true)
	team.Scope = "/moved"
	if st.Teams.Save(team) != nil {
		t.Fatal("change shared directory")
	}
	checkSession(t, st, other.ID, two, false)
	two = start(other)
	if st.Teams.Delete(team.ID) != nil {
		t.Fatal("remove team")
	}
	checkSession(t, st, other.ID, two, false)
}
