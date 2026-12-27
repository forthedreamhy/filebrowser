package bolt

import (
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/asdine/storm/v3"
	"github.com/asdine/storm/v3/q"
	bolt "go.etcd.io/bbolt"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/share"
	"github.com/filebrowser/filebrowser/v2/users"
)

type shareBackend struct {
	db *storm.DB
}

func (s shareBackend) All() ([]*share.Link, error) {
	var v []*share.Link
	err := s.db.All(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return v, fberrors.ErrNotExist
	}

	return s.withScopes(v, err)
}

func (s shareBackend) FindByUserID(id uint) ([]*share.Link, error) {
	var v []*share.Link
	err := s.db.Select(q.Eq("UserID", id)).Find(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return v, fberrors.ErrNotExist
	}

	return s.withScopes(v, err)
}

func (s shareBackend) withScopes(links []*share.Link, err error) ([]*share.Link, error) {
	if err != nil {
		return nil, err
	}
	err = s.db.Bolt.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(legacyScopes); b != nil {
			for _, l := range links {
				if l.OwnerScope == "" {
					l.OwnerScope = string(b.Get(userKey(l.UserID)))
				}
			}
		}
		return nil
	})
	return links, err
}

// Legacy links lack an owner scope. Remember the original directory once, on
// the first move after upgrade, without rewriting any existing share records.
var legacyScopes = []byte("legacyShareScopes")

func rememberShareScope(tx *bolt.Tx, userID uint, scope string) error {
	b, err := tx.CreateBucketIfNotExists(legacyScopes)
	if err != nil {
		return err
	}
	key := userKey(userID)
	if b.Get(key) != nil {
		return nil
	}
	return b.Put(key, []byte(path.Join("/", filepath.ToSlash(scope))))
}

func (s shareBackend) GetByHash(hash string) (*share.Link, error) {
	var v share.Link
	err := s.db.Bolt.View(func(tx *bolt.Tx) error {
		n := s.db.WithTransaction(tx)
		if err := n.One("Hash", hash, &v); err != nil || v.OwnerScope != "" {
			return err
		}
		if b := tx.Bucket(legacyScopes); b != nil {
			v.OwnerScope = string(b.Get(userKey(v.UserID)))
		}
		if v.OwnerScope == "" {
			// Resolve in the same snapshot, even if the owner moves concurrently.
			var owner users.User
			if err := n.One("ID", v.UserID, &owner); err != nil {
				if errors.Is(err, storm.ErrNotFound) {
					return nil
				}
				return err
			}
			v.OwnerScope = path.Join("/", filepath.ToSlash(owner.Scope))
		}
		return nil
	})
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}

	return &v, err
}

func (s shareBackend) GetPermanent(path string, id uint) (*share.Link, error) {
	var v share.Link
	err := s.db.Select(q.Eq("Path", path), q.Eq("Expire", 0), q.Eq("UserID", id)).First(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}

	return &v, err
}

func (s shareBackend) Gets(path string, id uint) ([]*share.Link, error) {
	var v []*share.Link
	err := s.db.Select(q.Eq("Path", path), q.Eq("UserID", id)).Find(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return v, fberrors.ErrNotExist
	}

	return s.withScopes(v, err)
}

func (s shareBackend) Save(l *share.Link) error {
	return s.db.Save(l)
}

func (s shareBackend) Delete(hash string) error {
	err := s.db.DeleteStruct(&share.Link{Hash: hash})
	if errors.Is(err, storm.ErrNotFound) {
		return nil
	}
	return err
}

func (s shareBackend) DeleteWithPathPrefix(pathPrefix string, userID, teamID uint, scope string) error {
	// Share paths are stored without a trailing slash
	prefix := strings.TrimRight(pathPrefix, "/")

	var links []*share.Link
	if err := s.db.Prefix("Path", prefix, &links); err != nil {
		if errors.Is(err, storm.ErrNotFound) {
			return nil
		}
		return err
	}

	links, err := s.withScopes(links, nil)
	if err != nil {
		return err
	}
	for _, link := range links {
		if link.UserID != userID || link.TeamID != teamID || (link.OwnerScope != "" && link.OwnerScope != scope) {
			continue
		}

		if link.Path != prefix && !strings.HasPrefix(link.Path, prefix+"/") {
			continue
		}

		err = errors.Join(err, s.db.DeleteStruct(&share.Link{Hash: link.Hash}))
	}
	return err
}
