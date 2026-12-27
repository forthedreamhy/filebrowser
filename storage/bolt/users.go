package bolt

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/asdine/storm/v3"
	bolt "go.etcd.io/bbolt"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/rules"
	"github.com/filebrowser/filebrowser/v2/users"
)

type usersBackend struct {
	db *storm.DB
}

func (st usersBackend) GetBy(i interface{}) (user *users.User, err error) {
	user = &users.User{}

	var arg string
	switch i.(type) {
	case uint:
		arg = "ID"
	case string:
		arg = "Username"
	default:
		return nil, fberrors.ErrInvalidDataType
	}

	err = st.db.One(arg, i, user)

	if err != nil {
		if errors.Is(err, storm.ErrNotFound) {
			return nil, fberrors.ErrNotExist
		}
		return nil, err
	}

	return
}

func (st usersBackend) GetByScope(scope string) (*users.User, error) {
	all, err := st.Gets()
	if err != nil {
		return nil, err
	}
	want := path.Join("/", filepath.ToSlash(scope))
	for _, u := range all {
		if strings.EqualFold(path.Join("/", filepath.ToSlash(u.Scope)), want) {
			return u, nil
		}
	}
	return nil, fberrors.ErrNotExist
}

func (st usersBackend) Gets() ([]*users.User, error) {
	var allUsers []*users.User
	err := st.db.All(&allUsers)
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}

	if err != nil {
		return allUsers, err
	}

	return allUsers, err
}

func sameAccess(a, b *users.User) bool {
	return a.Username == b.Username && a.Password == b.Password && a.Scope == b.Scope &&
		a.LockPassword == b.LockPassword && a.Perm == b.Perm && slices.Equal(a.Commands, b.Commands) &&
		slices.EqualFunc(a.Rules, b.Rules, func(x, y rules.Rule) bool {
			return x.Allow == y.Allow && x.Path == y.Path && x.Regex == y.Regex &&
				(x.Regexp == y.Regexp || (x.Regexp != nil && y.Regexp != nil && x.Regexp.Raw == y.Regexp.Raw))
		})
}

func (st usersBackend) Save(user *users.User) error {
	return st.write(user, true)
}

func (st usersBackend) Update(user *users.User, fields ...string) error {
	return st.write(user, false, fields...)
}

// Account changes and revocation must commit together, including CLI and hook updates.
func (st usersBackend) write(user *users.User, create bool, fields ...string) error {
	err := st.db.Bolt.Update(func(tx *bolt.Tx) error {
		n := st.db.WithTransaction(tx)
		var old users.User
		err := n.One("ID", user.ID, &old)
		if user.ID == 0 || errors.Is(err, storm.ErrNotFound) {
			if !create {
				return fberrors.ErrNotExist
			}
			if err := n.Save(user); err != nil {
				return err
			}
			if err := validateTeams(n); err != nil {
				return err
			}
			return revokeSessions(tx, user.ID)
		}
		if err != nil {
			return err
		}
		next := user
		if len(fields) > 0 {
			merged := old
			for _, field := range fields {
				value := reflect.ValueOf(user).Elem().FieldByName(field)
				if !value.IsValid() || field == "ID" || field == "Fs" {
					return fmt.Errorf("invalid field: %s", field)
				}
				reflect.ValueOf(&merged).Elem().FieldByName(field).Set(value)
			}
			next = &merged
		}
		if old.Scope != next.Scope {
			if err := rememberShareScope(tx, user.ID, old.Scope); err != nil {
				return err
			}
		}
		if !sameAccess(&old, next) {
			if err := revokeSessions(tx, user.ID); err != nil {
				return err
			}
		}
		if err := n.Save(next); err != nil {
			return err
		}
		if old.Scope != next.Scope || old.Perm.Admin != next.Perm.Admin {
			return validateTeams(n)
		}
		return nil
	})
	if errors.Is(err, storm.ErrAlreadyExists) {
		return fberrors.ErrExist
	}
	return err
}

func (st usersBackend) DeleteByID(id uint) error {
	return st.db.Bolt.Update(func(tx *bolt.Tx) error {
		if err := removeTeamMemberships(st.db.WithTransaction(tx), id); err != nil {
			return err
		}
		if err := st.db.WithTransaction(tx).DeleteStruct(&users.User{ID: id}); err != nil {
			return err
		}
		return revokeSessions(tx, id)
	})
}

func (st usersBackend) DeleteByUsername(username string) error {
	user, err := st.GetBy(username)
	if err != nil {
		return err
	}

	return st.DeleteByID(user.ID)
}

func (st usersBackend) CountAdmins() (int, error) {
	count := 0

	err := st.db.Bolt.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(reflect.TypeOf(users.User{}).Name()))
		if bucket == nil {
			return nil
		}

		c := bucket.Cursor()
		for _, v := c.First(); v != nil; _, v = c.Next() {
			var u users.User
			if err := st.db.Codec().Unmarshal(v, &u); err != nil {
				return err
			}
			if u.Perm.Admin {
				count++
			}
		}

		return nil
	})

	return count, err
}
