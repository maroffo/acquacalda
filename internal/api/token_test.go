// ABOUTME: Exercises local API credential creation and reuse in isolated directories.
// ABOUTME: Unsafe files must fail closed without replacement or disclosure.

package api

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadToken(t *testing.T) {
	dir := t.TempDir()
	token, err := LoadToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := hex.DecodeString(token); err != nil || len(raw) != 32 || token != strings.ToLower(token) {
		t.Fatal("expected 32 random bytes in lowercase hex")
	}
	for name, mode := range map[string]os.FileMode{"api-auth": 0o700, "api-auth/token": 0o600} {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil || st.Mode().Perm() != mode {
			t.Fatalf("unexpected permissions for %s", name)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "api-auth", "token"))
	if err != nil || string(raw) != token+"\n" {
		t.Fatal("unexpected file format")
	}
	again, err := LoadToken(dir)
	if err != nil || again != token {
		t.Fatal("credential changed on restart")
	}
	other, err := LoadToken(t.TempDir())
	if err != nil || other == token {
		t.Fatal("different service directories must have separate credentials")
	}
}

func TestRejectUnsafeToken(t *testing.T) {
	for _, kind := range []string{"permissions", "directory permissions", "directory link", "link", "hard link", "empty", "junk", "oversize", "directory"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "api-auth")
			path := filepath.Join(dir, "token")
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			token, err := LoadToken(base)
			check(err)
			switch kind {
			case "permissions":
				check(os.Chmod(path, 0o644))
			case "directory permissions":
				check(os.Chmod(dir, 0o755))
			case "directory link":
				check(os.Rename(dir, dir+".old"))
				check(os.Symlink(dir+".old", dir))
			case "link":
				check(os.Rename(path, path+".old"))
				check(os.Symlink(path+".old", path))
			case "hard link":
				check(os.Link(path, path+".other"))
			case "empty":
				check(os.Truncate(path, 0))
			case "junk":
				check(os.WriteFile(path, []byte(strings.Repeat("x", 64)+"\n"), 0o600))
			case "oversize":
				check(os.WriteFile(path, []byte(token+"\nextra"), 0o600))
			case "directory":
				check(os.Remove(path))
				check(os.Mkdir(path, 0o700))
			}
			before, _ := os.ReadFile(path)
			got, err := LoadToken(base)
			if err == nil || got != "" || strings.Contains(err.Error(), token) {
				t.Fatal("unsafe credential accepted or disclosed")
			}
			if after, _ := os.ReadFile(path); string(after) != string(before) {
				t.Fatal("unsafe credential overwritten")
			}
		})
	}
}
