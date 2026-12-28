//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

func admin() bool { return os.Geteuid() == 0 }

// locale is the language setting of the terminal.
func locale() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// ours returns the first program that only the administrator can replace. The
// guard lets the resolver out, so a file that other programs can write to must
// never take its place. Without any it returns the last path, and the resolver
// says that the program is missing.
func ours(paths ...string) string {
	for _, p := range paths {
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		safe := true
		for at := real; safe; at = filepath.Dir(at) {
			st, err := os.Stat(at)
			if err != nil {
				safe = false
				break
			}
			s, ok := st.Sys().(*syscall.Stat_t)
			safe = ok && s.Uid == 0 && st.Mode().Perm()&0o002 == 0
			if at == filepath.Dir(at) {
				break
			}
		}
		if safe {
			return real
		}
	}
	return paths[len(paths)-1]
}
