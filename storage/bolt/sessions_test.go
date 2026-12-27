package bolt

import (
	"crypto/rand"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/asdine/storm/v3"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/rules"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

func openSessionDB(t *testing.T, file string) (*storage.Storage, func()) {
	t.Helper()
	db, err := storm.Open(file)
	if err != nil {
		t.Fatal("open test database")
	}
	closeDB := sync.OnceFunc(func() {
		if db.Close() != nil {
			t.Error("close test database")
		}
	})
	t.Cleanup(closeDB)
	st, err := NewStorage(db)
	if err != nil {
		t.Fatal("initialize session storage")
	}
	return st, closeDB
}

func checkSession(t *testing.T, st *storage.Storage, uid uint, session storage.Session, want bool) {
	t.Helper()
	if ok, err := st.Sessions.Valid(uid, session.ID, session.TokenID); err != nil || ok != want {
		t.Fatalf("expected session validity %t", want)
	}
}

func TestSessionRotationAcrossRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "db")
		st, closeDB := openSessionDB(t, file)
		u := &users.User{Username: rand.Text(), Password: rand.Text()}
		if st.Users.Save(u) != nil {
			t.Fatal("save user")
		}
		expires := time.Now().Add(time.Hour)
		initial, err := st.Sessions.Start(u, expires)
		if err != nil {
			t.Fatal("start session")
		}
		closeDB()
		st, _ = openSessionDB(t, file)
		checkSession(t, st, u.ID, initial, true)

		var wg sync.WaitGroup
		var results [2]storage.Session
		for i := range results {
			wg.Go(func() {
				renewed, err := st.Sessions.Renew(u.ID, initial.ID, initial.TokenID, expires)
				if err != nil {
					t.Error("concurrent renewal failed")
				}
				results[i] = renewed
			})
		}
		wg.Wait()
		current := results[0]
		if current != results[1] || current.ID != initial.ID || current.TokenID == initial.TokenID {
			t.Fatal("concurrent renewals must produce one new generation")
		}
		checkSession(t, st, u.ID, initial, true)
		time.Sleep(11 * time.Second) // virtual time, beyond the previous generation's grace period
		checkSession(t, st, u.ID, initial, false)
		if _, err := st.Sessions.Renew(u.ID, initial.ID, initial.TokenID, expires); !errors.Is(err, fberrors.ErrNotExist) {
			t.Fatal("previous generation must not renew after the grace period")
		}
		checkSession(t, st, u.ID, current, true)
		if st.Sessions.Revoke(u.ID, current.ID) != nil {
			t.Fatal("revoke session")
		}
		checkSession(t, st, u.ID, current, false)
		if _, err := st.Sessions.Renew(u.ID, current.ID, current.TokenID, expires); !errors.Is(err, fberrors.ErrNotExist) {
			t.Fatal("renewal must not recreate a revoked session")
		}
	})
}

func TestAccountChangesInvalidateSessions(t *testing.T) {
	st, _ := openSessionDB(t, filepath.Join(t.TempDir(), "db"))
	u := users.User{Username: rand.Text(), Password: rand.Text()}
	if st.Users.Save(&u) != nil {
		t.Fatal("save user")
	}
	expires := time.Now().Add(time.Hour)
	for _, tc := range []struct {
		field  string
		change func()
		keep   bool
	}{
		{"Perm", func() { u.Perm.Download = true }, false},
		{"Rules", func() { u.Rules = []rules.Rule{{Regex: true, Regexp: &rules.Regexp{Raw: rand.Text()}}} }, false},
		{"SingleClick", func() { u.SingleClick = true }, true},
		{"Commands", func() { u.Commands = []string{rand.Text()} }, false},
		{"LockPassword", func() { u.LockPassword = true }, false},
		{"Scope", func() { u.Scope = "/" + rand.Text() }, false},
		{"Username", func() { u.Username = rand.Text() }, false},
		{"Password", func() { u.Password = rand.Text() }, false},
	} {
		before := u
		session, err := st.Sessions.Start(&before, expires)
		if err != nil {
			t.Fatalf("start session before %s change", tc.field)
		}
		tc.change()
		if st.Users.Update(&u, tc.field) != nil {
			t.Fatalf("update %s", tc.field)
		}
		checkSession(t, st, u.ID, session, tc.keep)
		_, err = st.Sessions.Start(&before, expires)
		if (tc.keep && err != nil) || (!tc.keep && !errors.Is(err, fberrors.ErrNotExist)) {
			t.Fatalf("incorrect authentication snapshot handling after %s change", tc.field)
		}
	}

	session, err := st.Sessions.Start(&u, expires)
	if err != nil || st.Users.Delete(u.ID) != nil {
		t.Fatal("delete account with active session")
	}
	checkSession(t, st, u.ID, session, false)
	if _, err := st.Sessions.Start(&u, expires); !errors.Is(err, fberrors.ErrNotExist) {
		t.Fatal("deleted account must not start a session")
	}
}
