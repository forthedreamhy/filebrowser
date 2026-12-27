package storage

import (
	"time"

	"github.com/filebrowser/filebrowser/v2/auth"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/share"
	"github.com/filebrowser/filebrowser/v2/users"
)

// Storage is a storage powered by a Backend which makes the necessary
// verifications when fetching and saving data to ensure consistency.
type Storage struct {
	Users    users.Store
	Sessions SessionStore
	Teams    TeamStore
	Share    *share.Storage
	Auth     *auth.Storage
	Settings *settings.Storage
}

type Session struct {
	ID        string
	TokenID   string
	ExpiresAt int64
}

type SessionStore interface {
	Start(user *users.User, expiresAt time.Time) (Session, error)
	Valid(userID uint, id, tokenID string) (bool, error)
	Renew(userID uint, id, tokenID string, expiresAt time.Time) (Session, error)
	Switch(userID uint, id, tokenID string, expiresAt time.Time) (Session, error)
	Revoke(userID uint, id string) error
	RevokeAll(userID uint) error
}
