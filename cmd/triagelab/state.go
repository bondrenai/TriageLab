package main

import (
	"io/fs"
	"os"
	"path/filepath"
)

// restorePrivateModes takes back the group access that Kubernetes grants to
// every file of a volume mounted with an fsGroup. The ticket and repository
// stores refuse state that is not private to its user, so without this a pod
// restart would lock the workspace out of its own files. A setgid root with
// group access is the mark that mount leaves. Anything open to other users
// stays as it is for the stores to refuse.
func restorePrivateModes(output string) error {
	for _, name := range []string{".tickets", ".repos"} {
		root := filepath.Join(output, name)
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSetgid == 0 || info.Mode().Perm()&0o070 == 0 {
			continue
		}
		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			mode := info.Mode().Perm()
			if !info.IsDir() && !info.Mode().IsRegular() || mode&0o007 != 0 || mode&0o070 == 0 {
				return nil
			}
			return os.Chmod(path, mode&^0o070)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
