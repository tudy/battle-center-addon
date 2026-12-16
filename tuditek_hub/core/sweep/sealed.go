package sweep

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"

	"github.com/tudy/tuditek-hub/core/crypt"
)

// The daily backup is sealed with the hub key (core/crypt). The store is serialised in memory, so no plain copy
// of it is ever written to disk, and the restore check loads the backup into memory too.
// shortcut: with no key (KEY_PATH unset or unreadable) the backup is written plain, as before HB15; upgrade when the key home is set.

// writeSealed writes the store as a sealed backup at path. A nil key writes the plain copy.
func writeSealed(src *sql.DB, path string, key []byte) error {
	plain, err := serialize(src)
	if err != nil {
		return fmt.Errorf("backup copy: %w", err)
	}
	if key == nil {
		return os.WriteFile(path, plain, 0o600)
	}
	return crypt.WriteFile(path, plain, key)
}

// countSealed opens the backup at path with key (nil: a plain backup), loads it in memory and counts its rows.
func countSealed(path string, key []byte) (int64, error) {
	var plain []byte
	var err error
	if key == nil {
		plain, err = os.ReadFile(path)
	} else {
		plain, err = crypt.ReadFile(path, key)
	}
	if err != nil {
		return 0, err
	}
	db, err := sql.Open("sqlite", "file::memory:")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	ctx := context.Background()
	c, err := db.Conn(ctx) // one connection: an in-memory database lives on its connection
	if err != nil {
		return 0, err
	}
	defer c.Close()
	err = c.Raw(func(dc any) error {
		d, ok := dc.(interface{ Deserialize([]byte) error })
		if !ok {
			return errors.New("sqlite driver cannot load a backup in memory")
		}
		return d.Deserialize(plain)
	})
	if err != nil {
		return 0, err
	}
	var n int64
	err = c.QueryRowContext(ctx, `SELECT COUNT(*) FROM changes`).Scan(&n)
	return n, err
}

// serialize returns the main database as one byte slice.
func serialize(db *sql.DB) ([]byte, error) {
	c, err := db.Conn(context.Background())
	if err != nil {
		return nil, err
	}
	defer c.Close()
	var out []byte
	err = c.Raw(func(dc any) error {
		s, ok := dc.(interface{ Serialize() ([]byte, error) })
		if !ok {
			return errors.New("sqlite driver cannot copy the store in memory")
		}
		var e error
		out, e = s.Serialize()
		return e
	})
	return out, err
}
