// ABOUTME: End-to-end test of `acquacalda run`: the built binary, a fake `security` on PATH and a fake plug over HTTP
// ABOUTME: Heats now through the API, stops with SIGTERM; asserts exit 0, only signed reads at the plug, a stored decision

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/synth"
)

const (
	e2eKeyService = "acquacalda-e2e-service"
	e2eKey        = "e2e-fake-plug-key-not-a-secret"
)

// plugCall is one request the fake plug received.
type plugCall struct {
	method, namespace string
	signOK            bool
}

// recordingPlug answers GET Appliance.System.All and Appliance.Control.Electricity like an
// idle MSS210P, checks md5(messageId + key + timestamp), and records every request.
type recordingPlug struct {
	mu    sync.Mutex
	calls []plugCall
}

func (p *recordingPlug) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	var req struct {
		Header struct {
			MessageID string `json:"messageId"`
			Method    string `json:"method"`
			Namespace string `json:"namespace"`
			Timestamp int64  `json:"timestamp"`
			Sign      string `json:"sign"`
		} `json:"header"`
	}
	if r.Method != http.MethodPost || r.URL.Path != "/config" || json.Unmarshal(raw, &req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h := req.Header
	sum := md5.Sum([]byte(h.MessageID + e2eKey + strconv.FormatInt(h.Timestamp, 10)))
	signOK := h.Sign == hex.EncodeToString(sum[:])
	p.mu.Lock()
	p.calls = append(p.calls, plugCall{method: h.Method, namespace: h.Namespace, signOK: signOK})
	p.mu.Unlock()

	payload, method := `{"error":{"code":5000}}`, "ERROR"
	switch {
	case !signOK:
	case h.Method == "GET" && h.Namespace == "Appliance.System.All":
		payload, method = `{"all":{"digest":{"togglex":[{"channel":0,"onoff":1}]}}}`, "GETACK"
	case h.Method == "GET" && h.Namespace == "Appliance.Control.Electricity":
		payload, method = `{"electricity":{"channel":0,"current":12,"voltage":2302,"power":1500}}`, "GETACK"
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"header":{"messageId":%q,"method":%q,"namespace":%q,"payloadVersion":1,"timestamp":%d},"payload":%s}`,
		h.MessageID, method, h.Namespace, h.Timestamp, payload)
}

// lockedBuffer collects the output of the binary, which exec writes from its own goroutine.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (p *recordingPlug) recorded() []plugCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]plugCall(nil), p.calls...)
}

// fakeSecurity writes a `security` script that prints the test key for the test service only,
// and exits 44 (item not found) for anything else, like the real command.
func fakeSecurity(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		`if [ "$1" = find-generic-password ] && [ "$2" = -s ] && [ "$3" = ` + e2eKeyService + ` ] && [ "$4" = -w ]; then` + "\n" +
		"  echo " + e2eKey + "\n  exit 0\nfi\nexit 44\n"
	if err := os.WriteFile(filepath.Join(dir, "security"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// editConfig rewrites fields of a configuration file written by writeConfig.
func editConfig(t *testing.T, path string, edit func(map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	if raw, err = json.MarshalIndent(m, "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunDryRun(t *testing.T) {
	bin := buildBinary(t)
	plug := &recordingPlug{}
	plugSrv := httptest.NewServer(plug)
	t.Cleanup(plugSrv.Close)

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "acquacalda.sqlite")
	end := time.Now().Truncate(time.Second)
	writeStore(t, dbPath, synth.Default(end.Add(-12*time.Hour), end).Samples()) // a cutoff to start from
	cfgPath := writeConfig(t, dir, dbPath, filepath.Join(dir, "no-termometri.sqlite"))
	listen := freeLoopbackAddr(t)
	editConfig(t, cfgPath, func(m map[string]any) {
		m["listen"] = listen
		plugCfg := m["plug"].(map[string]any)
		plugCfg["host"] = strings.TrimPrefix(plugSrv.URL, "http://")
		plugCfg["keychain_service"] = e2eKeyService
		plugCfg["poll_seconds"] = 1
	})
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), bin, "run", "-config", cfgPath)
	cmd.Env = []string{"TZ=UTC", "HOME=" + home, "PATH=" + fakeSecurity(t) + ":" + os.Getenv("PATH")}
	stderr := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = stderr, stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			_ = cmd.Process.Kill()
			t.Logf("run killed at cleanup: %v", <-exited)
		}
	})

	base := "http://" + listen
	var token string
	call := func(method, path string, payload ...string) (int, []byte, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(strings.Join(payload, "")))
		if err != nil {
			return 0, nil, err
		}
		if len(payload) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		return resp.StatusCode, body, err
	}
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !cond() {
			select {
			case err := <-exited:
				t.Fatalf("run exited early (%v) while waiting for %s\n%s", err, what, stderr.String())
			default:
			}
			if time.Now().After(deadline) {
				t.Fatalf("after 20 s: %s\n%s", what, stderr.String())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	waitFor("the API", func() bool {
		code, _, err := call(http.MethodGet, "/v1/status")
		return err == nil && code == http.StatusUnauthorized
	})
	data, err := os.ReadFile(filepath.Join(dir, "api-auth", "token"))
	if err != nil || len(data) != 65 {
		t.Fatal("missing service credential")
	}
	token = strings.TrimSpace(string(data))
	if code, _, err := call(http.MethodGet, "/v1/status"); err != nil || code != http.StatusOK {
		t.Fatal("authenticated status failed")
	}
	if code, body, err := call(http.MethodPost, "/v1/heat-now"); err != nil || code != http.StatusOK {
		t.Fatalf("heat-now: %d %s %v", code, body, err)
	}
	var status struct {
		Mode string `json:"mode"`
		Plug *struct {
			On     bool    `json:"on"`
			PowerW float64 `json:"power_w"`
		} `json:"plug"`
		Evaluation *struct {
			Decision *struct {
				On             bool      `json:"on"`
				Reason         string    `json:"reason"`
				Stale          bool      `json:"stale"`
				MeterCutoff    time.Time `json:"meter_cutoff"`
				ReportedLiters int       `json:"reported_liters"`
				TankC          float64   `json:"tank_c"`
			} `json:"decision"`
		} `json:"evaluation"`
	}
	waitFor(`a fresh "manuale" decision`, func() bool {
		_, body, err := call(http.MethodGet, "/v1/status")
		if err != nil || json.Unmarshal(body, &status) != nil {
			return false
		}
		d := status.Evaluation
		return d != nil && d.Decision != nil && d.Decision.Reason == "manuale" && !d.Decision.Stale
	})
	if status.Mode != "dry-run" || status.Plug == nil || !status.Plug.On || status.Plug.PowerW != 1.5 || !status.Evaluation.Decision.On {
		t.Errorf("status %+v, want dry-run, the plug's reading, and the shadow heating", status)
	}

	const path = "/v1/completed-showers"
	before := *status.Evaluation.Decision
	report := fmt.Sprintf(`{"meter_cutoff":%q,"previous_liters":0,"liters":65}`, before.MeterCutoff.Format(time.RFC3339))
	if code, body, err := call(http.MethodPut, path, report); err != nil || code != http.StatusOK {
		t.Fatalf("report: %d %s %v", code, body, err)
	}
	waitFor("a single provisional shower debit", func() bool {
		_, body, err := call(http.MethodGet, "/v1/status")
		status.Evaluation = nil
		if err != nil || json.Unmarshal(body, &status) != nil || status.Evaluation == nil {
			return false
		}
		d := status.Evaluation.Decision
		return d != nil && d.ReportedLiters == 65 && d.TankC < before.TankC
	})
	if code, _, err := call(http.MethodPut, path, report); err != nil || code != http.StatusConflict {
		t.Fatalf("duplicate report: %d %v", code, err)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		stopped = true
		if err != nil {
			t.Fatalf("run after SIGTERM: %v\n%s", err, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("run did not stop within 15 s of SIGTERM\n%s", stderr.String())
	}

	calls := plug.recorded()
	if len(calls) < 2 {
		t.Fatalf("the plug got %d requests, want the collector's reads", len(calls))
	}
	for _, c := range calls {
		if c.method != "GET" || (c.namespace != "Appliance.System.All" && c.namespace != "Appliance.Control.Electricity") || !c.signOK {
			t.Errorf("the plug received %s %s (signature ok %v): the dry run may only read", c.method, c.namespace, c.signOK)
		}
	}

	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM decisions WHERE mode = 'dry-run' AND reason = 'manuale' AND desired_on = 1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Errorf("no stored dry-run decision to heat for the manual request\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), token) {
		t.Error("API credential logged")
	}
	if strings.Contains(stderr.String(), e2eKey) {
		t.Errorf("the key appeared in the output")
	}
}
