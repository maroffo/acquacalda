// ABOUTME: Creates and reads the per-configuration shared API credential.
// ABOUTME: Checks ownership and permissions on open descriptors before reading any data.

package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const tokenBytes = 32

// LoadToken expects the directory containing the service configuration.
// Only the service creates the token. Never repair or rotate an existing file.
func LoadToken(base string) (string, error) {
	path := filepath.Join(base, "api-auth")
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("cartella del token API: %w", err)
	}
	dir, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", fmt.Errorf("cartella del token API: %w", err)
	}
	defer func() { _ = dir.Close() }()
	if !privateFile(dir, os.ModeDir|0o700) {
		return "", errors.New("cartella api-auth non privata, richiesti proprietario corrente e permessi 0700")
	}

	const flags = unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	fd, err := unix.Openat(int(dir.Fd()), "token", flags|unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY, 0o600)
	create := err == nil
	if errors.Is(err, unix.EEXIST) {
		fd, err = unix.Openat(int(dir.Fd()), "token", flags|unix.O_RDONLY, 0)
	}
	if err != nil {
		return "", fmt.Errorf("apertura del token API: %w", err)
	}
	f := os.NewFile(uintptr(fd), "api-auth/token")
	defer func() { _ = f.Close() }()
	if !privateFile(f, 0o600) {
		return "", errors.New("file del token API non privato, richiesti file regolare, proprietario corrente e permessi 0600")
	}
	if create {
		var raw [tokenBytes]byte
		_, _ = rand.Read(raw[:])
		token := hex.EncodeToString(raw[:])
		if _, err := f.WriteString(token + "\n"); err != nil {
			return "", fmt.Errorf("scrittura del token API: %w", err)
		}
		if err := f.Sync(); err != nil {
			return "", fmt.Errorf("salvataggio del token API: %w", err)
		}
		return token, nil
	}

	const size = 2 * tokenBytes
	data, err := io.ReadAll(io.LimitReader(f, size+2))
	if err != nil || len(data) != size+1 || data[size] != '\n' || !validToken(string(data[:size])) {
		return "", errors.New("formato del token API non valido")
	}
	return string(data[:size]), nil
}

func privateFile(f *os.File, mode os.FileMode) bool {
	info, err := f.Stat()
	if err != nil || info.Mode() != mode {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && (info.IsDir() || st.Nlink == 1)
}

func validToken(token string) bool {
	if len(token) != 2*tokenBytes {
		return false
	}
	for _, c := range token {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
