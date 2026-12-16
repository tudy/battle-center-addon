package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBadNamesAndExistingFolderAreRefused(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"", "Chores", "9lives", "my-module", "type", "../x"} {
		if err := generate(root, bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	if err := generate(root, "chores"); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, "chores"); err == nil {
		t.Fatal("a second generate over the same folder was accepted")
	}
}

// The generated module must compile and pass its own tests. The temp folder is a Go module that points at this
// repository, so the generated code imports the real core packages.
func TestGeneratedModuleCompilesAndPasses(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	gomod := "module gentmp\n\ngo 1.26.0\n\nrequire github.com/tudy/tuditek-hub v0.0.0\n\nreplace github.com/tudy/tuditek-hub => " + repo + "\n"
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "go.sum"), sum, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(tmp, "chores"); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "./modules/chores/")
	cmd.Dir = tmp
	// The temp module may need its go.mod tidied (the requirements it copies are not all direct), which is fine in a temp folder.
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the generated module does not compile or pass its tests: %v\n%s", err, out)
	}
}
