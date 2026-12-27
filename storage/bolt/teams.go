package bolt

import (
	"errors"
	"slices"
	"strings"

	"github.com/asdine/storm/v3"
	bolt "go.etcd.io/bbolt"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

type teamStore struct{ db *storm.DB }

func listTeams(n storm.Node) ([]storage.Team, error) {
	teams := []storage.Team{}
	err := n.All(&teams)
	if errors.Is(err, storm.ErrNotFound) {
		return teams, nil
	}
	return teams, err
}

func (s teamStore) List() ([]storage.Team, error) {
	return listTeams(s.db)
}

func getTeam(n storm.Node, id uint) (*storage.Team, error) {
	var team storage.Team
	err := n.One("ID", id, &team)
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	return &team, nil
}

func (s teamStore) Get(id uint) (*storage.Team, error) {
	return getTeam(s.db, id)
}

func (s teamStore) Save(team *storage.Team) error {
	if team == nil {
		return fberrors.ErrInvalidTeam
	}
	// Storm assigns an ID during Save. Publish it only after the transaction commits.
	next := *team
	next.Name = strings.TrimSpace(next.Name)
	if next.Name == "" || strings.ContainsAny(next.Name, "\r\n\x00") {
		return fberrors.ErrInvalidTeam
	}
	scope, err := users.TeamScope(next.Scope)
	if err != nil {
		return err
	}
	next.Scope = scope
	if next.Members == nil {
		next.Members = []storage.TeamMember{}
	}
	if err := s.write(next.ID, &next); err != nil {
		return err
	}
	*team = next
	return nil
}

func (s teamStore) Delete(id uint) error {
	if id == 0 {
		return fberrors.ErrNotExist
	}
	return s.write(id, nil)
}

// A nil replacement removes only the team configuration, never the directory.
func (s teamStore) write(id uint, next *storage.Team) error {
	return s.db.Bolt.Update(func(tx *bolt.Tx) error {
		n := s.db.WithTransaction(tx)
		var cfg settings.Settings
		err := n.Get("config", "settings", &cfg)
		if err != nil && !errors.Is(err, storm.ErrNotFound) {
			return err
		}
		if !cfg.TeamIsolation {
			return fberrors.ErrTeamScope
		}
		// IDs left in this map have gained, lost or changed access.
		affected := make(map[uint]bool)
		sameScope := false
		if id != 0 {
			old, err := getTeam(n, id)
			if err != nil {
				return err
			}
			if next != nil && old.Name == next.Name && old.Scope == next.Scope && slices.Equal(old.Members, next.Members) {
				return nil
			}
			sameScope = next != nil && next.Scope == old.Scope
			for _, member := range old.Members {
				affected[member.UserID] = member.ReadOnly
			}
		}
		if next == nil {
			if err := n.DeleteStruct(&storage.Team{ID: id}); err != nil {
				return err
			}
		} else {
			if err := n.Save(next); err != nil {
				return err
			}
			if err := validateTeams(n); err != nil {
				return err
			}
			for _, member := range next.Members {
				if readOnly, ok := affected[member.UserID]; sameScope && ok && readOnly == member.ReadOnly {
					delete(affected, member.UserID)
				} else {
					affected[member.UserID] = member.ReadOnly
				}
			}
		}
		for userID := range affected {
			if err := revokeSessions(tx, userID); err != nil {
				return err
			}
		}
		return nil
	})
}

func removeTeamMemberships(n storm.Node, id uint) error {
	teams, err := listTeams(n)
	if err != nil {
		return err
	}
	for _, team := range teams {
		before := len(team.Members)
		team.Members = slices.DeleteFunc(team.Members, func(m storage.TeamMember) bool { return m.UserID == id })
		if len(team.Members) != before {
			if err := n.Save(&team); err != nil {
				return err
			}
		}
	}
	return nil
}
