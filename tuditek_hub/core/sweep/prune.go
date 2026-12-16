package sweep

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// keepBackups is how many sealed daily backups stay on disk; each rides inside every HA full backup.
const keepBackups = 14

// sweptName matches only the files Sweep writes, so Prune never touches anything else in the folder.
var sweptName = regexp.MustCompile(`^sync-\d{4}-\d{2}-\d{2}\.sealed$`)

// Prune deletes all but the newest keep sweep backups in dir. The names sort by date, so the newest come last.
func Prune(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && sweptName.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for i := 0; i < len(names)-keep; i++ {
		if err := os.Remove(filepath.Join(dir, names[i])); err != nil {
			return err
		}
	}
	return nil
}
