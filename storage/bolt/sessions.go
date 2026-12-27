package bolt

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/asdine/storm/v3"
	bolt "go.etcd.io/bbolt"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

type sessionStore struct{ db *storm.DB }

// Each login has its own session. Only opaque identifiers and times are stored.
type sessionRecord struct {
	storage.Session
	PreviousID string
	RotatedAt  int64
}

var sessionBucket = []byte("sessions")

func userKey(id uint) []byte {
	return []byte(strconv.FormatUint(uint64(id), 10))
}

func sessionBucketFor(tx *bolt.Tx, userID uint) *bolt.Bucket {
	if root := tx.Bucket(sessionBucket); root != nil {
		return root.Bucket(userKey(userID))
	}
	return nil
}

func (r sessionRecord) save(b *bolt.Bucket) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return b.Put([]byte(r.ID), raw)
}

func (s sessionStore) Start(user *users.User, expiresAt time.Time) (storage.Session, error) {
	record := sessionRecord{Session: storage.Session{ID: rand.Text(), TokenID: rand.Text(), ExpiresAt: expiresAt.Unix()}}
	err := s.db.Bolt.Update(func(tx *bolt.Tx) error {
		// Don't issue a session if the account changed during authentication.
		var current users.User
		err := s.db.WithTransaction(tx).One("ID", user.ID, &current)
		if errors.Is(err, storm.ErrNotFound) {
			return fberrors.ErrNotExist
		}
		if err != nil {
			return err
		}
		if !sameAccess(user, &current) {
			return fberrors.ErrNotExist
		}
		root, err := tx.CreateBucketIfNotExists(sessionBucket)
		if err != nil {
			return err
		}
		b, err := root.CreateBucketIfNotExists(userKey(user.ID))
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		var expired [][]byte
		if err := b.ForEach(func(k, v []byte) error {
			var old sessionRecord
			if err := json.Unmarshal(v, &old); err != nil {
				return err
			}
			if old.ExpiresAt <= now {
				expired = append(expired, k)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, k := range expired {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return record.save(b)
	})
	return record.Session, err
}

// JWT validation handles expiry, including the trusted proxy exception.
// In-flight requests from another tab can use the previous generation briefly.
func findSession(b *bolt.Bucket, id, tokenID string) (sessionRecord, error) {
	var r sessionRecord
	if b == nil || id == "" || tokenID == "" {
		return r, fberrors.ErrNotExist
	}
	v := b.Get([]byte(id))
	if v == nil {
		return r, fberrors.ErrNotExist
	}
	if err := json.Unmarshal(v, &r); err != nil {
		return r, err
	}
	if tokenID == r.TokenID || (tokenID == r.PreviousID && time.Since(time.Unix(0, r.RotatedAt)) < 10*time.Second) {
		return r, nil
	}
	return r, fberrors.ErrNotExist
}

func (s sessionStore) Valid(userID uint, id, tokenID string) (bool, error) {
	err := s.db.Bolt.View(func(tx *bolt.Tx) error {
		_, err := findSession(sessionBucketFor(tx, userID), id, tokenID)
		return err
	})
	if errors.Is(err, fberrors.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (s sessionStore) Renew(userID uint, id, tokenID string, expiresAt time.Time) (storage.Session, error) {
	return s.rotate(userID, id, tokenID, expiresAt, false)
}

func (s sessionStore) Switch(userID uint, id, tokenID string, expiresAt time.Time) (storage.Session, error) {
	return s.rotate(userID, id, tokenID, expiresAt, true)
}

func (s sessionStore) rotate(userID uint, id, tokenID string, expiresAt time.Time, switching bool) (storage.Session, error) {
	var session storage.Session
	err := s.db.Bolt.Update(func(tx *bolt.Tx) error {
		b := sessionBucketFor(tx, userID)
		r, err := findSession(b, id, tokenID)
		if err != nil {
			return err
		}
		// Simultaneous renewals return the same generation. A revoked session
		// can never be recreated by a renewal already in progress.
		if switching || tokenID == r.TokenID {
			r.PreviousID, r.RotatedAt = r.TokenID, time.Now().UnixNano()
			if switching {
				// A request from the old directory must never run in the new one.
				r.PreviousID = ""
			}
			r.TokenID, r.ExpiresAt = rand.Text(), expiresAt.Unix()
			if err := r.save(b); err != nil {
				return err
			}
		}
		session = r.Session
		return nil
	})
	return session, err
}

func (s sessionStore) Revoke(userID uint, id string) error {
	return s.db.Bolt.Update(func(tx *bolt.Tx) error {
		if b := sessionBucketFor(tx, userID); b != nil {
			return b.Delete([]byte(id))
		}
		return nil
	})
}

func revokeSessions(tx *bolt.Tx, userID uint) error {
	if sessionBucketFor(tx, userID) == nil {
		return nil
	}
	return tx.Bucket(sessionBucket).DeleteBucket(userKey(userID))
}

func (s sessionStore) RevokeAll(userID uint) error {
	return s.db.Bolt.Update(func(tx *bolt.Tx) error { return revokeSessions(tx, userID) })
}
