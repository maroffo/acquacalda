// ABOUTME: Reads the Meross key from the macOS Keychain with the security command
// ABOUTME: Errors name the service only: neither the key nor the command output ever appear in them

package meross

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// errSecItemNotFound is the exit status of security when the Keychain has no such item.
const errSecItemNotFound = 44

// runFunc runs a command and returns its standard output.
type runFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// LoadKey returns the generic password stored in the Keychain under service.
func LoadKey(ctx context.Context, service string) (string, error) {
	return loadKey(ctx, service, runCommand)
}

func loadKey(ctx context.Context, service string, run runFunc) (string, error) {
	if strings.TrimSpace(service) == "" {
		return "", errors.New("meross key: empty Keychain service name")
	}
	out, err := run(ctx, "security", "find-generic-password", "-s", service, "-w")
	if err != nil {
		// err comes from os/exec and holds the exit status, never the output.
		if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.ExitCode() == errSecItemNotFound {
			return "", fmt.Errorf("chiave Meross non trovata nel Portachiavi (servizio %q): salvala con "+
				"\"security add-generic-password -s %s -a acquacalda -w\", che la chiede senza mostrarla: %w", service, service, err)
		}
		return "", fmt.Errorf("meross key: read Keychain service %q: %w", service, err)
	}
	key := strings.TrimSpace(string(out))
	if key == "" {
		return "", fmt.Errorf("meross key: Keychain service %q holds an empty password", service)
	}
	return key, nil
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
