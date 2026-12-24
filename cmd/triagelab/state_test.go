package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bondrenai/TriageLab/internal/coderepo"
)

func TestRestorePrivateModesAfterAnFSGroupMount(t *testing.T) {
	output := t.TempDir()
	root := filepath.Join(output, ".repos")
	modes := map[string]os.FileMode{}
	set := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		modes[path] = info.Mode()
	}
	write := func(path, content string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if err := coderepo.Save(root, nil); err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(root, "registry.json")
	nested := write(filepath.Join(root, "bundles", "one"), "x")
	open := write(filepath.Join(root, "open"), "x")
	outside := write(filepath.Join(output, "outside"), "x")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	// The kubelet adds rw for the group everywhere, and x and setgid on directories.
	shared := os.ModeSetgid | 0o770
	set(root, shared)
	set(filepath.Dir(nested), shared)
	set(registry, 0o660)
	set(nested, 0o660)
	set(open, 0o664)
	set(outside, 0o660)
	if modes[root]&os.ModeSetgid == 0 {
		t.Skip("this filesystem does not keep setgid directories")
	}
	if _, err := coderepo.Load(root); err == nil {
		t.Fatal("the store accepted a group-writable registry")
	}

	if err := restorePrivateModes(output); err != nil {
		t.Fatal(err)
	}
	if _, err := coderepo.Load(root); err != nil {
		t.Fatalf("the store still refuses its own registry: %v", err)
	}
	for path, want := range map[string]os.FileMode{root: 0o700, filepath.Dir(nested): 0o700, nested: 0o600, open: 0o664, outside: 0o660} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, info.Mode(), err, want)
		}
	}

	// Group access that no mount explains is the store's to refuse.
	set(registry, 0o660)
	if err := restorePrivateModes(output); err != nil {
		t.Fatal(err)
	}
	if _, err := coderepo.Load(root); err == nil {
		t.Fatal("group access without the mount's mark was accepted")
	}
}
