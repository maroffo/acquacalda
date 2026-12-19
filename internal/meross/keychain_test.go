// ABOUTME: Tests for reading the Meross key from the macOS Keychain through a fake command runner
// ABOUTME: Never touches the real Keychain; proves the key and the command output stay out of errors

package meross

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

type fakeRunner struct {
	stdout []byte
	err    error
	calls  [][]string
}

func (f *fakeRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	return f.stdout, f.err
}

func TestLoadKeyRunsSecurity(t *testing.T) {
	r := &fakeRunner{stdout: []byte(testKey + "\n")}
	key, err := loadKey(t.Context(), "meross-local-key", r.run)
	if err != nil {
		t.Fatalf("loadKey: %v", err)
	}
	if key != testKey {
		t.Error("key not trimmed or not returned")
	}
	want := []string{"security", "find-generic-password", "-s", "meross-local-key", "-w"}
	if len(r.calls) != 1 || !slices.Equal(r.calls[0], want) {
		t.Errorf("ran %v, want %v", r.calls, want)
	}
}

func TestLoadKeyErrors(t *testing.T) {
	cases := []struct {
		name    string
		service string
		runner  *fakeRunner
	}{
		{"empty service", "", &fakeRunner{stdout: []byte(testKey)}},
		{"blank service", "  ", &fakeRunner{stdout: []byte(testKey)}},
		{"command fails with key on stdout", "svc", &fakeRunner{stdout: []byte(testKey + "\n"), err: errors.New("exit status 44")}},
		{"empty output", "svc", &fakeRunner{stdout: []byte(" \n")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key, err := loadKey(t.Context(), tc.service, tc.runner.run)
			if err == nil {
				t.Fatal("want error")
			}
			if key != "" {
				t.Error("a failed load must not return a key")
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("error leaks the key: %v", err)
			}
		})
	}
}

func TestLoadKeySkipsRunnerForEmptyService(t *testing.T) {
	r := &fakeRunner{}
	if _, err := loadKey(t.Context(), "", r.run); err == nil {
		t.Fatal("want error")
	}
	if len(r.calls) != 0 {
		t.Errorf("runner called %d times, want 0", len(r.calls))
	}
}

// TestLoadKeyMissingItem (review M7): security exits with 44 when the Keychain has no such
// item; the error then says, in Italian, how to store the key.
func TestLoadKeyMissingItem(t *testing.T) {
	exit44 := exec.CommandContext(t.Context(), "sh", "-c", "exit 44").Run()
	if ee, ok := errors.AsType[*exec.ExitError](exit44); !ok || ee.ExitCode() != 44 {
		t.Fatalf("setup: %v, want exit status 44", exit44)
	}
	_, err := loadKey(t.Context(), "acquacalda-test-service", (&fakeRunner{err: exit44}).run)
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"non trovata", `"acquacalda-test-service"`, "security add-generic-password -s acquacalda-test-service -a acquacalda -w"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}

	exit1 := exec.CommandContext(t.Context(), "sh", "-c", "exit 1").Run()
	_, err = loadKey(t.Context(), "svc", (&fakeRunner{err: exit1}).run)
	if err == nil || strings.Contains(err.Error(), "add-generic-password") || !strings.Contains(err.Error(), `"svc"`) {
		t.Errorf("other failures keep the generic error naming the service, got %v", err)
	}
}
