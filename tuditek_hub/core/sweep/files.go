package sweep

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/crypt"
)

// OW3: the files people gave the hub (photos, receipts, shares) are in the nightly backup too. Each is sealed once
// into files/ of the backup folder: a file is named by its SHA-256, so it never changes. They are read and written
// in small pieces, so a large one takes no memory.

const (
	filesDir  = "files" // beside the store, and in the backup folder
	sealedExt = ".sealed"
	opened    = 4 // copies opened a night: the newest, and others in turn until each has been
)

var uploadName = regexp.MustCompile(`^[0-9a-f]{64}$`) // not an upload still on its way

// small are the files beside the store without which a restored hub shows nobody their own things.
var small = []string{"people.json", "devices.json"}

// keepFiles seals every file the backup does not hold yet, reads a few files and their copies again, and returns how many
// the backup holds. A file the hub lost or that was damaged is put back from its copy; that is an error for the night, so it is seen.
func keepFiles(storePath, backupDir string, key []byte, now time.Time) (int, error) {
	data := filepath.Dir(storePath)
	entries, err := os.ReadDir(filepath.Join(data, filesDir))
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	var names []string
	size := map[string]int64{}
	newest, at := 0, time.Time{}
	for _, e := range entries {
		if e.IsDir() || !uploadName.MatchString(e.Name()) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return 0, err
		}
		if fi.ModTime().After(at) {
			newest, at = len(names), fi.ModTime()
		}
		names = append(names, e.Name())
		size[e.Name()] = fi.Size()
	}
	if err := keepSmall(data, backupDir, key); err != nil {
		return 0, err
	}
	to := filepath.Join(backupDir, filesDir)
	lost := bringBack(storePath, to, size, key)
	if len(names) == 0 {
		return 0, lost
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return 0, errors.Join(lost, err)
	}
	bad := map[string]error{}
	for _, name := range names {
		fi, err := os.Stat(filepath.Join(to, name+sealedExt))
		if err == nil && fi.Size() == sealedSize(size[name]) {
			continue
		}
		if err := sealFile(data, to, name, key); err != nil {
			bad[name] = mend(data, to, name, key, err)
		}
	}
	look := map[string]bool{names[newest]: true}
	day := int(now.Unix() / (24 * 60 * 60))
	for i := range opened - 1 {
		look[names[(day*(opened-1)+i)%len(names)]] = true
	}
	for name := range look {
		if bad[name] != nil {
			continue
		}
		if err := whole(data, name); err != nil {
			bad[name] = mend(data, to, name, key, err)
			continue
		}
		err := openCopy(to, name, key, io.Discard)
		if err != nil {
			log.Printf("backup of file %s: %v; made again", name, err)
			if err = sealFile(data, to, name, key); err == nil {
				err = openCopy(to, name, key, io.Discard)
			}
		}
		if err != nil {
			bad[name] = err
		}
	}
	for _, name := range names {
		if err := bad[name]; err != nil { // one is enough to read: a full disk would name them all
			return len(names) - len(bad), errors.Join(lost, fmt.Errorf("%d of %d photos and papers could not be backed up: %w", len(bad), len(names), err))
		}
	}
	return len(names), lost
}

// bringBack puts back from the backup every file a row names and the hub no longer has (have), and says so for a night.
func bringBack(storePath, from string, have map[string]int64, key []byte) error {
	named, err := namedFiles(storePath)
	if err != nil {
		return fmt.Errorf("photos and papers were not compared with the store: %w", err)
	}
	back, gone := 0, 0
	var why error
	for name := range named {
		if _, ok := have[name]; ok {
			continue
		}
		if err := putBack(filepath.Dir(storePath), from, name, key); err != nil {
			gone, why = gone+1, err
			continue
		}
		back++
	}
	switch {
	case gone > 0:
		return fmt.Errorf("%d photos or papers are missing on the hub and not in the backup, %d were put back: %w", gone, back, why)
	case back > 0:
		return fmt.Errorf("%d photos or papers were missing on the hub and are put back from the backup", back)
	}
	return nil
}

// namedFiles are the files the store's shares, notes and things hold, by the newest version of each row.
func namedFiles(storePath string) (map[string]bool, error) {
	db, err := open(storePath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT data FROM current JOIN changes USING (seq) WHERE current.tbl IN ('shares','notes','things') AND NOT deleted`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]bool{}
	add := func(name string) {
		if uploadName.MatchString(name) {
			names[name] = true
		}
	}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var r struct {
			FileRef string
			Files   []struct{ SHA256 string }
		}
		if json.Unmarshal(data, &r) != nil {
			continue // a bad row names nothing; the pages say so
		}
		add(strings.TrimPrefix(r.FileRef, "sha256:"))
		for _, f := range r.Files {
			add(f.SHA256)
		}
	}
	return names, rows.Err()
}

// putBack makes the hub's own file again from its sealed copy.
func putBack(data, from, name string, key []byte) error {
	dir := filepath.Join(data, filesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return replace(filepath.Join(dir, name), func(w io.Writer) error { return openCopy(from, name, key, w) })
}

// mend puts a damaged file back when there is a good copy. It returns what was wrong, for the card of the night.
func mend(data, from, name string, key []byte, why error) error {
	if !errors.Is(why, errFileDamaged) {
		return why
	}
	if err := putBack(data, from, name, key); err != nil {
		return fmt.Errorf("%w, and there is no good copy: %w", why, err)
	}
	return fmt.Errorf("%w; it is put back from the backup", why)
}

var errFileDamaged = errors.New("damaged on the hub")

// whole fails when the hub's file is not the one its name says.
func whole(data, name string) error {
	f, err := os.Open(filepath.Join(data, filesDir, name))
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != name {
		return fmt.Errorf("file %s is %w", name, errFileDamaged)
	}
	return nil
}

// keepSmall seals the small files, each only when it changed.
func keepSmall(data, backupDir string, key []byte) error {
	for _, name := range small {
		plain, err := os.ReadFile(filepath.Join(data, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		path := filepath.Join(backupDir, name+sealedExt)
		if old, err := crypt.ReadFile(path, key); err == nil && bytes.Equal(old, plain) {
			continue
		}
		if err := crypt.WriteFile(path, plain, key); err != nil {
			return err
		}
	}
	return nil
}

// sealFile makes the sealed copy of one file. A file that is no longer what its name says never replaces a copy.
func sealFile(data, to, name string, key []byte) error {
	src, err := os.Open(filepath.Join(data, filesDir, name))
	if err != nil {
		return err
	}
	defer src.Close()
	return replace(filepath.Join(to, name+sealedExt), func(w io.Writer) error {
		h := sha256.New()
		if err := seal(w, io.TeeReader(src, h), key); err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != name {
			return fmt.Errorf("file %s is %w", name, errFileDamaged)
		}
		return nil
	})
}

// openCopy writes the file in a sealed copy to w and fails when it is not the one its name says.
func openCopy(from, name string, key []byte, w io.Writer) error {
	f, err := os.Open(filepath.Join(from, name+sealedExt))
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if err := unseal(io.MultiWriter(w, h), f, key); err != nil {
		return fmt.Errorf("copy of %s: %w", name, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != name {
		return fmt.Errorf("copy of %s holds another file", name)
	}
	return nil
}

// replace writes path whole or not at all.
func replace(path string, write func(io.Writer) error) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // gone already once renamed
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// A sealed file is fileMagic, a random salt, then pieces of the file, each sealed with AES-256-GCM under a key made
// from the hub key and the salt. A piece's nonce is its number and whether it is the last, so pieces cannot be
// left out, moved or cut off. core/crypt seals in memory and stays the one for rows and small files.
const (
	fileMagic = "TTF1"
	saltSize  = 32
	piece     = 64 << 10
	tagSize   = 16
)

func sealedSize(plain int64) int64 {
	pieces := max(1, (plain+piece-1)/piece)
	return int64(len(fileMagic)) + saltSize + plain + pieces*tagSize
}

func seal(w io.Writer, r io.Reader, key []byte) error {
	head := make([]byte, len(fileMagic)+saltSize)
	copy(head, fileMagic)
	if _, err := rand.Read(head[len(fileMagic):]); err != nil {
		return err
	}
	gcm, err := fileCipher(key, head)
	if err != nil {
		return err
	}
	if _, err := w.Write(head); err != nil {
		return err
	}
	return pieces(r, piece, func(nonce, b []byte) error {
		_, err := w.Write(gcm.Seal(b[:0], nonce, b, nil))
		return err
	})
}

func unseal(w io.Writer, r io.Reader, key []byte) error {
	head := make([]byte, len(fileMagic)+saltSize)
	if _, err := io.ReadFull(r, head); err != nil || string(head[:len(fileMagic)]) != fileMagic {
		return crypt.ErrNotSealed
	}
	gcm, err := fileCipher(key, head)
	if err != nil {
		return err
	}
	return pieces(r, piece+tagSize, func(nonce, b []byte) error {
		plain, err := gcm.Open(b[:0], nonce, b, nil)
		if err != nil {
			return crypt.ErrWrongKey
		}
		_, err = w.Write(plain)
		return err
	})
}

func fileCipher(key, head []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("key must be 32 bytes")
	}
	k, err := hkdf.Key(sha256.New, key, head[len(fileMagic):], fileMagic, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// pieces calls do with each size bytes of r, the last may be shorter (an empty r is one empty piece), and its nonce.
func pieces(r io.Reader, size int, do func(nonce, b []byte) error) error {
	br := bufio.NewReaderSize(r, size)
	buf := make([]byte, size, size+tagSize) // room to seal in place
	nonce := make([]byte, 12)
	for i := uint64(0); ; i++ {
		n, err := io.ReadFull(br, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		_, err = br.Peek(1)
		if err != nil && err != io.EOF {
			return err
		}
		last := err == io.EOF
		binary.BigEndian.PutUint64(nonce, i)
		if last {
			nonce[11] = 1
		}
		if err := do(nonce, buf[:n]); err != nil || last {
			return err
		}
	}
}
