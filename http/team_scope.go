package fbhttp

import (
	"errors"
	"net/http"
	"time"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/users"
)

// applyTeam always starts from the current account fetched for this request.
// A team's permissions can only reduce what the account itself may do.
func (d *data) applyTeam(id uint) error {
	if id == 0 {
		if !d.allowedTeam(d.user) {
			return fberrors.ErrPermissionDenied
		}
		d.teamID = 0
		return nil
	}
	if !d.settings.TeamIsolation {
		return fberrors.ErrPermissionDenied
	}
	team, err := d.store.Teams.Get(id)
	if errors.Is(err, fberrors.ErrNotExist) {
		return fberrors.ErrPermissionDenied
	}
	if err != nil {
		return err
	}
	for _, member := range team.Members {
		if member.UserID != d.user.ID {
			continue
		}
		if users.CheckTeamDirectory(d.server.Root, team.Scope) != nil {
			return fberrors.ErrPermissionDenied
		}
		u := d.user
		u.Perm.Admin, u.Perm.Execute = false, false
		u.Commands = []string{}
		if member.ReadOnly {
			u.Perm = users.Permissions{Download: u.Perm.Download}
		}
		u.Scope, u.Fs = team.Scope, nil
		d.teamID = id
		return u.Clean(d.server.Root, false)
	}
	return fberrors.ErrPermissionDenied
}

type teamChoice struct {
	ID       uint   `json:"id"`
	Name     string `json:"name"`
	ReadOnly bool   `json:"readOnly"`
}

// Members don't need physical directories or the other members' identities.
var myTeamsHandler = withSession(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	choices := []teamChoice{}
	if d.settings.TeamIsolation {
		teams, err := d.store.Teams.List()
		if err != nil {
			return errToStatus(err), err
		}
		for _, team := range teams {
			for _, member := range team.Members {
				if member.UserID == d.user.ID {
					choices = append(choices, teamChoice{team.ID, team.Name, member.ReadOnly})
					break
				}
			}
		}
	}
	return renderJSON(w, r, choices)
})

func switchTeamHandler(expiration time.Duration) handleFunc {
	return withSession(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		id, err := getUserID(r)
		if err != nil {
			return http.StatusBadRequest, err
		}
		d.auditTeamID = id
		if err := d.applyTeam(id); err != nil {
			return errToStatus(err), err
		}
		w.Header().Set("X-Renew-Token", "false")
		return printToken(w, d, expiration, true)
	})
}
