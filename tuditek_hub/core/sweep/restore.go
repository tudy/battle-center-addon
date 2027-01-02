package sweep

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tudy/tuditek-hub/core/crypt"
)

// Restore puts the newest sealed backup that opens, and every file, into dataDir, which must not hold a store yet.
// It returns the backup used and the number of files. A file that does not open is left out and named in the error;
// the rest is restored all the same.
func Restore(backupDir, dataDir string, key []byte) (string, int, error) {
	db := filepath.Join(dataDir, "sync.db")
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		return "", 0, fmt.Errorf("%s is there already; nothing changed", db)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", 0, err
	}
	rows := db + ".copy" // the store gets its own name last
	defer os.Remove(rows)
	used, err := "", errors.New("no sealed backup in "+backupDir)
	for _, e := range slices.Backward(entries) { // sorted by name, so by date
		if !sweptName.MatchString(e.Name()) {
			continue
		}
		err = replace(rows, func(w io.Writer) error { return openStore(filepath.Join(backupDir, e.Name()), key, w) })
		if err == nil {
			_, err = testFile(rows)
		}
		if err == nil {
			used = e.Name()
			break
		}
		err = fmt.Errorf("%s: %w", e.Name(), err)
	}
	if err != nil {
		return "", 0, err
	}
	to := filepath.Join(dataDir, filesDir)
	if err := os.MkdirAll(to, 0o700); err != nil {
		return "", 0, err
	}
	var bad []error
	for _, name := range small {
		plain, err := crypt.ReadFile(filepath.Join(backupDir, name+sealedExt), key)
		if err == nil {
			err = os.WriteFile(filepath.Join(dataDir, name), plain, 0o600)
		}
		if err != nil && !os.IsNotExist(err) {
			bad = append(bad, fmt.Errorf("%s: %w", name, err))
		}
	}
	from := filepath.Join(backupDir, filesDir)
	copies, err := os.ReadDir(from)
	if err != nil && !os.IsNotExist(err) {
		return "", 0, err
	}
	n := 0
	for _, e := range copies {
		name, sealed := strings.CutSuffix(e.Name(), sealedExt)
		if !sealed || !uploadName.MatchString(name) {
			continue
		}
		err := replace(filepath.Join(to, name), func(w io.Writer) error { return openCopy(from, name, key, w) })
		if err != nil {
			bad = append(bad, err)
			continue
		}
		n++
	}
	// The rows last: until they are there, the same restore can be run again.
	err = os.Rename(rows, db)
	return used, n, errors.Join(append(bad, err)...)
}
