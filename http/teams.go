package fbhttp

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

var teamsGetHandler = withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	teams, err := d.store.Teams.List()
	if err != nil {
		return errToStatus(err), err
	}
	return renderJSON(w, r, teams)
})

var teamPostHandler = withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	return saveTeam(w, r, d, 0)
})

var teamPutHandler = withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	id, err := getUserID(r)
	if err != nil || id == 0 {
		return http.StatusBadRequest, fberrors.ErrInvalidTeam
	}
	d.auditTeamID = id
	return saveTeam(w, r, d, id)
})

func saveTeam(w http.ResponseWriter, r *http.Request, d *data, id uint) (int, error) {
	if !d.settings.TeamIsolation {
		return http.StatusForbidden, nil
	}
	var team storage.Team
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAuthBodySize)).Decode(&team); err != nil || team.ID != id {
		return http.StatusBadRequest, fberrors.ErrInvalidTeam
	}
	if err := users.CheckTeamDirectory(d.server.Root, team.Scope); err != nil {
		return http.StatusBadRequest, fberrors.ErrTeamScope
	}
	// Account provisioning allows missing directories. Teams only bind existing ones.
	info, err := os.Lstat(filepath.Join(d.server.Root, team.Scope))
	if err != nil || !info.IsDir() {
		return http.StatusBadRequest, fberrors.ErrTeamScope
	}
	if err := d.store.Teams.Save(&team); err != nil {
		return errToStatus(err), err
	}
	d.auditTeamID = team.ID
	if err := checkCurrentSession(w, d); err != nil {
		return http.StatusInternalServerError, err
	}
	return renderJSON(w, r, team)
}

var teamDeleteHandler = withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	if !d.settings.TeamIsolation {
		return http.StatusForbidden, nil
	}
	id, err := getUserID(r)
	if err != nil || id == 0 {
		return http.StatusBadRequest, fberrors.ErrInvalidTeam
	}
	d.auditTeamID = id
	if err := d.store.Teams.Delete(id); err != nil {
		return errToStatus(err), err
	}
	if err := checkCurrentSession(w, d); err != nil {
		return http.StatusInternalServerError, err
	}
	return http.StatusNoContent, nil
})
