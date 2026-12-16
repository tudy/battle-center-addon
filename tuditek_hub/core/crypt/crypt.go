// Package crypt encrypts the data file and its backups at rest (AES-256-GCM). The key is kept outside the data folder.
package crypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const magic = "TTC1"

var (
	ErrNotSealed = errors.New("file is not encrypted by this hub")
	ErrWrongKey  = errors.New("cannot open: wrong key or damaged file")
)

// NewKey returns a new random 32-byte key.
func NewKey() ([]byte, error) {
	k := make([]byte, 32)
	_, err := io.ReadFull(rand.Reader, k)
	return k, err
}

// SaveKey writes the key as one base64 line, readable only by its owner.
func SaveKey(keyPath string, k []byte) error {
	return os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600)
}

// LoadKey reads the key. It refuses a key file inside dataDir, so a copy of the data folder never carries the key.
func LoadKey(keyPath, dataDir string) ([]byte, error) {
	abs, err := filepath.Abs(keyPath)
	if err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if rel, err := filepath.Rel(dir, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, errors.New("key file sits inside the data folder; move it to the add-on secret location")
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(k) != 32 {
		return nil, errors.New("key file must hold one base64 line of 32 bytes")
	}
	return k, nil
}

// IsSealed reports whether b was written by Seal.
func IsSealed(b []byte) bool { return bytes.HasPrefix(b, []byte(magic)) }

// Seal encrypts plain. The output is magic, a random nonce, then the ciphertext with its tag.
func Seal(key, plain []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	out := append([]byte(magic), nonce...)
	return gcm.Seal(out, nonce, plain, []byte(magic)), nil
}

// Open decrypts a blob from Seal. A wrong key or any change to the bytes returns ErrWrongKey.
func Open(key, blob []byte) ([]byte, error) {
	if !IsSealed(blob) {
		return nil, ErrNotSealed
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	n := len(magic) + gcm.NonceSize()
	if len(blob) < n {
		return nil, ErrWrongKey
	}
	plain, err := gcm.Open(nil, blob[len(magic):n], blob[n:], []byte(magic))
	if err != nil {
		return nil, ErrWrongKey
	}
	return plain, nil
}

// WriteFile seals plain into path. Use it for the data file and for every backup.
func WriteFile(path string, plain, key []byte) error {
	blob, err := Seal(key, plain)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := writeSync(tmp, blob); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadFile opens the sealed file at path.
func ReadFile(path string, key []byte) ([]byte, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Open(key, blob)
}

// Migrate seals an existing plain file in place. It copies the plain file, checks the copy, seals a new file,
// checks that it opens to the same bytes, then removes the copy. It returns false when there is no plain file to seal.
func Migrate(path string, key []byte) (bool, error) {
	plain, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	copyPath := path + ".plain-copy"
	if IsSealed(plain) {
		// Already done. Remove a copy left by a crash, but only once the sealed file opens with this key.
		if _, err := ReadFile(path, key); err != nil {
			return false, err
		}
		if err := os.Remove(copyPath); err != nil && !os.IsNotExist(err) {
			return false, err
		}
		return false, nil
	}
	if err := writeSync(copyPath, plain); err != nil {
		return false, fmt.Errorf("copy: %w", err)
	}
	if back, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(back, plain) {
		return false, errors.New("copy does not match the original; nothing changed")
	}
	if err := WriteFile(path, plain, key); err != nil {
		return false, fmt.Errorf("seal (plain copy kept at %s): %w", copyPath, err)
	}
	if got, err := ReadFile(path, key); err != nil || !bytes.Equal(got, plain) {
		return false, fmt.Errorf("sealed file does not open back to the original (plain copy kept at %s)", copyPath)
	}
	return true, os.Remove(copyPath)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("key must be 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func writeSync(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
