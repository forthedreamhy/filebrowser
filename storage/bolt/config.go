package bolt

import (
	"errors"
	"path"
	"strings"

	"github.com/asdine/storm/v3"
	bolt "go.etcd.io/bbolt"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

type settingsBackend struct {
	db *storm.DB
}

func (s settingsBackend) Get() (*settings.Settings, error) {
	set := &settings.Settings{}
	return set, get(s.db, "settings", set)
}

func (s settingsBackend) Save(set *settings.Settings) error {
	return s.db.Bolt.Update(func(tx *bolt.Tx) error {
		n := s.db.WithTransaction(tx)
		if err := n.Set("config", "settings", set); err != nil {
			return err
		}
		return validateTeams(n)
	})
}

// Run in the same write transaction as the account, team or settings change.
// In isolation mode every personal and shared root must be disjoint.
func validateTeams(n storm.Node) error {
	var set settings.Settings
	err := n.Get("config", "settings", &set)
	if errors.Is(err, storm.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	teams, err := listTeams(n)
	if err != nil {
		return err
	}
	if !set.TeamIsolation {
		if len(teams) != 0 {
			return fberrors.ErrTeamScope
		}
		return nil
	}
	if set.Signup && !set.CreateUserDir {
		return fberrors.ErrTeamScope
	}
	var all []users.User
	if err := n.All(&all); err != nil && !errors.Is(err, storm.ErrNotFound) {
		return err
	}
	roots := make(map[string]bool)
	addRoot := func(raw string) error {
		scope, err := users.TeamScope(raw)
		if err != nil {
			return err
		}
		key := strings.ToLower(scope)
		if roots[key] {
			return fberrors.ErrTeamScope
		}
		roots[key] = true
		return nil
	}
	accounts := make(map[uint]bool, len(all))
	for _, user := range all {
		accounts[user.ID] = true
		if user.Perm.Admin {
			continue
		}
		if err := addRoot(user.Scope); err != nil {
			return err
		}
	}
	names := make(map[string]bool, len(teams))
	for _, team := range teams {
		name := strings.ToLower(team.Name)
		if names[name] {
			return fberrors.ErrExist
		}
		names[name] = true
		if err := addRoot(team.Scope); err != nil {
			return err
		}
		members := make(map[uint]bool, len(team.Members))
		for _, member := range team.Members {
			if !accounts[member.UserID] || members[member.UserID] {
				return fberrors.ErrInvalidTeam
			}
			members[member.UserID] = true
		}
	}
	for scope := range roots {
		for parent := path.Dir(scope); parent != "/"; parent = path.Dir(parent) {
			if roots[parent] {
				return fberrors.ErrTeamScope
			}
		}
	}
	return nil
}

func (s settingsBackend) GetServer() (*settings.Server, error) {
	server := &settings.Server{}
	return server, get(s.db, "server", server)
}

func (s settingsBackend) SaveServer(server *settings.Server) error {
	return save(s.db, "server", server)
}
