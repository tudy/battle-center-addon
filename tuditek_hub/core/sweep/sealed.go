package sweep

import (
	"bytes"
	"io"
	"os"

	"github.com/tudy/tuditek-hub/core/crypt"
)

// The daily backup is sealed with the hub key, in small pieces like the files (files.go), so its size takes no memory.
// Copies from before VF14 were sealed whole by core/crypt; openStore reads both.

// sealStore seals the plain store copy at plain as path.
func sealStore(plain, path string, key []byte) error {
	src, err := os.Open(plain)
	if err != nil {
		return err
	}
	defer src.Close()
	return replace(path, func(w io.Writer) error { return seal(w, src, key) })
}

// openStore writes the plain store in the sealed backup at path to w.
func openStore(path string, key []byte, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, len(fileMagic))
	if _, err := io.ReadFull(f, head); err != nil {
		return crypt.ErrNotSealed
	}
	if bytes.Equal(head, []byte(fileMagic)) {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return unseal(w, f, key)
	}
	plain, err := crypt.ReadFile(path, key)
	if err == nil {
		_, err = w.Write(plain)
	}
	return err
}

// countSealed restores the backup at path into a scratch file, tests it and counts its rows. The scratch file is a plain copy
// of the store, so it is made outside the backup folder and removed at once.
func countSealed(path string, key []byte) (int64, error) {
	scratch, err := os.CreateTemp("", "backup-test-*.db")
	if err != nil {
		return 0, err
	}
	defer os.Remove(scratch.Name())
	err = openStore(path, key, scratch)
	if cerr := scratch.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	return testFile(scratch.Name())
}
