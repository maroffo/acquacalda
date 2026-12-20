// ABOUTME: Integration test of the dry-run service: the real Meross client against a fake plug that checks every signature
// ABOUTME: Proves that collector, evaluator and API never send a ToggleX or any SET, and that read errors are logged and survived

package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/meross"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/synth"
)

const plugTestKey = "fake-plug-key-for-tests-only-7f3a"

// plugRequest is what the fake plug recorded of one request.
type plugRequest struct {
	Method, Namespace string
	SignOK            bool
}

// fakePlug answers like an MSS210P: it checks md5(messageId + key + timestamp) and answers
// GETACK for Appliance.System.All and Appliance.Control.Electricity. Anything else gets an
// ERROR reply, and is recorded so the test can fail on it.
type fakePlug struct {
	idle     atomic.Bool
	srv      *httptest.Server
	mu       sync.Mutex
	requests []plugRequest
	failNext int // answer HTTP 500 to this many requests first
}

func newFakePlug(t *testing.T) *fakePlug {
	t.Helper()
	f := &fakePlug{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePlug) host() string { return strings.TrimPrefix(f.srv.URL, "http://") }

func (f *fakePlug) recorded() []plugRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plugRequest(nil), f.requests...)
}

func (f *fakePlug) handle(w http.ResponseWriter, r *http.Request) {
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
	sum := md5.Sum([]byte(h.MessageID + plugTestKey + strconv.FormatInt(h.Timestamp, 10)))
	signOK := h.Sign == hex.EncodeToString(sum[:])

	f.mu.Lock()
	f.requests = append(f.requests, plugRequest{Method: h.Method, Namespace: h.Namespace, SignOK: signOK})
	fail := f.failNext > 0
	if fail {
		f.failNext--
	}
	f.mu.Unlock()

	if fail {
		http.Error(w, "busy", http.StatusInternalServerError)
		return
	}
	reply := func(method, payload string) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"header":{"messageId":%q,"method":%q,"namespace":%q,"payloadVersion":1,"timestamp":%d},"payload":%s}`,
			h.MessageID, method, h.Namespace, h.Timestamp, payload)
	}
	switch {
	case !signOK:
		reply("ERROR", `{"error":{"code":5001,"detail":"sign error"}}`)
	case h.Method == "GET" && h.Namespace == "Appliance.System.All":
		reply("GETACK", `{"all":{"digest":{"togglex":[{"channel":0,"onoff":1,"lmTime":1}]}}}`)
	case h.Method == "GET" && h.Namespace == "Appliance.Control.Electricity":
		if f.idle.Load() {
			reply("GETACK", `{"electricity":{"channel":0,"current":0,"voltage":2301,"power":0}}`)
			return
		}
		reply("GETACK", `{"electricity":{"channel":0,"current":5390,"voltage":2301,"power":1240500}}`)
	default:
		reply("ERROR", `{"error":{"code":5000,"detail":"not supported by the fake"}}`)
	}
}

func serviceConfig() config.Config {
	return config.Config{
		Mode:       config.ModeDryRun,
		Listen:     "127.0.0.1:8765",
		Plug:       config.Plug{Host: "unused", KeychainService: "unused", PollInterval: 30 * time.Second, Timeout: 2 * time.Second},
		Termometri: config.Termometri{OutdoorSensorID: "outdoor-test", FallbackInletC: 10},
		Tank:       config.Tank{Liters: 80, HeaterW: 1240, CutoffC: 90, AmbientC: 18, LossWAtCutoff: 60, UsableFraction: 0.85, ThermostatBandK: 3},
		Shower:     config.Shower{Liters: 65, MixC: 38, MinUsefulC: 40, BaseCount: 2},
		Schedule: config.Schedule{
			Night:          config.Window{Start: config.Clock{Hour: 23}, End: config.Clock{Hour: 6}},
			Day:            config.DayWindow{Start: config.Clock{Hour: 8}, End: config.Clock{Hour: 16, Minute: 20}, Weekdays: []time.Weekday{time.Monday}},
			ManualOverride: 2 * time.Hour,
			HysteresisK:    3,
			Horizon:        24 * time.Hour,
		},
		Calendar:        config.Calendar{VacationTitle: "Vacanza"},
		TariffEURPerKWh: 0.30,
	}
}

// serviceT0 is where the fake clock starts: a Monday at noon UTC, inside the test day window.
var serviceT0 = time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)

// fakeClock advances one second at every reading (review m21): every sample lands on its own
// second, so the tests do not wait for the wall clock, and the timeline is deterministic.
type fakeClock struct {
	base time.Time
	n    atomic.Int64
}

func (c *fakeClock) now() time.Time { return c.base.Add(time.Duration(c.n.Add(1)) * time.Second) }

// history is half a day of always-on samples ending at serviceT0, so that the first evaluation
// has a cutoff to start the shadow from.
func history() []store.Sample {
	return synth.Default(serviceT0.Add(-12*time.Hour), serviceT0).Samples()
}

type runningService struct {
	t      *testing.T
	st     *store.Store
	dbPath string
	base   string
	cancel context.CancelFunc
	done   chan error
	logs   *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startService runs the dry-run service with the real Meross client pointed at the fake plug,
// a fake clock, a fast collector and an evaluator that only a change in the inputs (or the
// start) wakes up within a test. past is stored before the start.
func startService(t *testing.T, plug *fakePlug, past []store.Sample) *runningService {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "acquacalda.sqlite")
	insertSamples(t, dbPath, past)
	st := openStore(t, dbPath)
	client := meross.New(plug.host(), plugTestKey, 2*time.Second)
	logs := &syncBuffer{}
	clock := &fakeClock{base: serviceT0}
	svc := &service{
		apiToken:  strings.Repeat("a", 64),
		cfg:       serviceConfig(),
		store:     st,
		plug:      readOnlyPlug{c: client},
		log:       slog.New(slog.NewTextHandler(logs, nil)),
		now:       clock.now,
		loc:       time.UTC,
		pollEvery: 20 * time.Millisecond,
		evalEvery: time.Hour,
		window:    7 * 24 * time.Hour,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rs := &runningService{t: t, st: st, dbPath: dbPath, base: "http://" + ln.Addr().String(), cancel: cancel, done: make(chan error, 1), logs: logs}
	go func() { rs.done <- svc.serve(ctx, ln) }()
	t.Cleanup(func() {
		if err := rs.stop(); err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return rs
}

func (rs *runningService) stop() error {
	rs.cancel()
	select {
	case err := <-rs.done:
		rs.done <- err // keep it for a second call
		return err
	case <-time.After(10 * time.Second):
		rs.t.Fatal("service did not stop within 10 s")
		return nil
	}
}

// eventually polls cond every 10 ms for up to 10 s of real time.
func (rs *runningService) eventually(what string, cond func() bool) {
	rs.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			rs.t.Fatalf("after 10 s: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitSamples waits until the store holds at least n samples from the collector.
func (rs *runningService) waitSamples(n int) []store.Sample {
	rs.t.Helper()
	var samples []store.Sample
	rs.eventually(fmt.Sprintf("want %d collected samples", n), func() bool {
		var err error
		samples, err = rs.st.Samples(rs.t.Context(), serviceT0, serviceT0.AddDate(1, 0, 0))
		if err != nil {
			rs.t.Fatal(err)
		}
		return len(samples) >= n
	})
	return samples
}

func (rs *runningService) call(method, path, body string) (int, []byte) {
	rs.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(rs.t.Context(), method, rs.base+path, rd)
	if err != nil {
		rs.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 64))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		rs.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// statusView is the part of GET /v1/status the tests read.
type statusView struct {
	Mode string `json:"mode"`
	Plug *struct {
		On     bool    `json:"on"`
		PowerW float64 `json:"power_w"`
	} `json:"plug"`
	Evaluation *struct {
		EnoughData bool `json:"enough_data"`
		Stale      bool `json:"stale"`
		Decision   *struct {
			At          time.Time `json:"at"`
			On          bool      `json:"on"`
			Reason      string    `json:"reason"`
			NeedReason  string    `json:"need_reason"`
			TankC       *float64  `json:"tank_c"`
			Uncertain   bool      `json:"uncertain"`
			Uncertainty string    `json:"uncertainty"`
		} `json:"decision"`
	} `json:"evaluation"`
}

func (rs *runningService) status() statusView {
	rs.t.Helper()
	code, body := rs.call(http.MethodGet, "/v1/status", "")
	if code != http.StatusOK {
		rs.t.Fatalf("status: %d %s", code, body)
	}
	var s statusView
	if err := json.Unmarshal(body, &s); err != nil {
		rs.t.Fatal(err)
	}
	return s
}

// waitDecision waits until the cached evaluation carries a decision satisfying ok.
func (rs *runningService) waitDecision(what string, ok func(statusView) bool) statusView {
	rs.t.Helper()
	var s statusView
	rs.eventually(what, func() bool {
		s = rs.status()
		return s.Evaluation != nil && s.Evaluation.Decision != nil && ok(s)
	})
	return s
}

// decisions reads the stored decisions, oldest first.
func (rs *runningService) decisions() (rows []struct {
	Mode, Reason string
	DesiredOn    bool
}) {
	rs.t.Helper()
	db, err := sql.Open("sqlite", "file:"+rs.dbPath+"?mode=ro")
	if err != nil {
		rs.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	q, err := db.QueryContext(rs.t.Context(), `SELECT mode, reason, desired_on FROM decisions ORDER BY ts`)
	if err != nil {
		rs.t.Fatal(err)
	}
	defer func() { _ = q.Close() }()
	for q.Next() {
		var r struct {
			Mode, Reason string
			DesiredOn    bool
		}
		if err := q.Scan(&r.Mode, &r.Reason, &r.DesiredOn); err != nil {
			rs.t.Fatal(err)
		}
		rows = append(rows, r)
	}
	return rows
}

// onlyReads fails the test if the plug received anything but signed GETs of the two reading
// namespaces.
func onlyReads(t *testing.T, plug *fakePlug, min int) {
	t.Helper()
	reqs := plug.recorded()
	if len(reqs) < min {
		t.Fatalf("the fake plug got %d requests, want at least %d", len(reqs), min)
	}
	for _, r := range reqs {
		if r.Namespace == "Appliance.Control.ToggleX" || r.Method != "GET" {
			t.Errorf("the dry run sent %s %s to the plug", r.Method, r.Namespace)
		}
		if r.Namespace != "Appliance.System.All" && r.Namespace != "Appliance.Control.Electricity" {
			t.Errorf("unexpected namespace %q", r.Namespace)
		}
		if !r.SignOK {
			t.Errorf("request %s %s carried a wrong signature", r.Method, r.Namespace)
		}
	}
}

func TestDryRunServiceNeverSwitchesThePlug(t *testing.T) {
	plug := newFakePlug(t)
	rs := startService(t, plug, nil)

	samples := rs.waitSamples(3)
	if s := samples[len(samples)-1]; !s.On || s.PowerW != 1240.5 || s.VoltageV == nil || *s.VoltageV != 230.1 || s.CurrentA == nil || *s.CurrentA != 5.39 {
		t.Errorf("sample %+v, want on, 1240.5 W, 230.1 V, 5.39 A", s)
	}
	if code, body := rs.call(http.MethodPost, "/v1/heat-now", ""); code != http.StatusOK {
		t.Fatalf("heat-now: %d %s", code, body)
	}
	st := rs.status()
	if st.Mode != "dry-run" || st.Plug == nil || !st.Plug.On || st.Plug.PowerW != 1240.5 {
		t.Errorf("status %+v, want dry-run with the plug on at 1240.5 W", st)
	}
	rs.waitSamples(len(samples) + 1)
	if err := rs.stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	onlyReads(t, plug, 8)
	if strings.Contains(rs.logs.String(), plugTestKey) {
		t.Errorf("the key appeared in the logs")
	}
}

// TestHeatNowDecidesOnButNeverSwitches (review M13): with a decision "on" from a manual
// request, the dry run stores it and still sends no command to the plug.
func TestHeatNowDecidesOnButNeverSwitches(t *testing.T) {
	plug := newFakePlug(t)
	rs := startService(t, plug, history())
	first := rs.waitDecision("first evaluation", func(statusView) bool { return true })
	if first.Evaluation.Decision.On {
		t.Fatalf("first decision %+v, want off in the day window", first.Evaluation.Decision)
	}
	if code, body := rs.call(http.MethodPost, "/v1/heat-now", ""); code != http.StatusOK {
		t.Fatalf("heat-now: %d %s", code, body)
	}
	rs.waitDecision(`decision "manuale"`, func(s statusView) bool { return s.Evaluation.Decision.Reason == "manuale" })
	rs.waitSamples(3)
	if err := rs.stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	rows := rs.decisions()
	if len(rows) < 2 {
		t.Fatalf("stored decisions %+v, want the first one and the manual one", rows)
	}
	if last := rows[len(rows)-1]; last.Mode != "dry-run" || last.Reason != "manuale" || !last.DesiredOn {
		t.Errorf("last stored decision %+v, want dry-run, manuale, desired on", last)
	}
	onlyReads(t, plug, 6)
}

// TestInputChangeReevaluates (review M14): the evaluator runs hourly here, so only the kick
// from the API can refresh the decision after the at-home switch.
func TestInputChangeReevaluates(t *testing.T) {
	plug := newFakePlug(t)
	rs := startService(t, plug, history())
	first := rs.waitDecision("first evaluation", func(statusView) bool { return true })
	if r := first.Evaluation.Decision.NeedReason; r != "giorno" {
		t.Fatalf("first need reason %q, want giorno (Monday noon, day window)", r)
	}
	if code, body := rs.call(http.MethodPut, "/v1/settings/at-home", `{"on":true}`); code != http.StatusOK {
		t.Fatalf("at-home: %d %s", code, body)
	}
	again := rs.waitDecision("re-evaluation after at-home", func(s statusView) bool { return s.Evaluation.Decision.NeedReason == "base" })
	if !again.Evaluation.Decision.At.After(first.Evaluation.Decision.At) {
		t.Errorf("decision at %v, want after the first one at %v", again.Evaluation.Decision.At, first.Evaluation.Decision.At)
	}
}

// TestStaleDecisionIsNotStored (review M5): the plug stopped answering an hour before the start,
// so the decision is stale: shown as such, not stored, and logged once per evaluation.
func TestStaleDecisionIsNotStored(t *testing.T) {
	plug := newFakePlug(t)
	plug.failNext = 1 << 30
	rs := startService(t, plug, synth.Default(serviceT0.Add(-12*time.Hour), serviceT0.Add(-time.Hour)).Samples())
	st := rs.waitDecision("first evaluation", func(statusView) bool { return true })
	if !st.Evaluation.Stale {
		t.Errorf("evaluation %+v, want a stale decision", st.Evaluation)
	}
	if err := rs.stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if rows := rs.decisions(); len(rows) != 0 {
		t.Errorf("stored decisions %+v, want none while stale", rows)
	}
	if n := strings.Count(rs.logs.String(), "decisione non salvata"); n != 1 {
		t.Errorf("logged %d stale-decision errors, want 1 (one evaluation):\n%s", n, rs.logs.String())
	}
}

func TestCollectorLogsReadErrorsAndContinues(t *testing.T) {
	plug := newFakePlug(t)
	plug.failNext = 3
	rs := startService(t, plug, nil)
	rs.waitSamples(2)
	if err := rs.stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}

	db, err := sql.Open("sqlite", "file:"+rs.dbPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	var msg string
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*), MIN(message) FROM errors`).Scan(&n, &msg); err != nil {
		t.Fatal(err)
	}
	if n < 2 || !strings.Contains(msg, "HTTP status 500") {
		t.Errorf("errors table has %d rows (first %q), want the failed reads", n, msg)
	}
	if strings.Contains(msg, plugTestKey) {
		t.Errorf("the key appeared in the error log")
	}
	if !strings.Contains(rs.logs.String(), "lettura della presa") {
		t.Errorf("logs %q, want the read failures", rs.logs.String())
	}
}

func TestReadOnlyPlugCannotSwitch(t *testing.T) {
	var plug meross.Reader = readOnlyPlug{c: meross.New("plug.invalid", "k", time.Second)}
	if _, ok := plug.(meross.Switcher); ok {
		t.Fatal("the plug handed to the dry run can be asserted to a Switcher")
	}
}

func TestEvaluatorStoresTheDecision(t *testing.T) {
	plug := newFakePlug(t)
	rs := startService(t, plug, history())
	st := rs.waitDecision("first evaluation", func(statusView) bool { return true })
	ev := st.Evaluation
	if !ev.EnoughData || ev.Stale || ev.Decision.Reason == "" || ev.Decision.TankC == nil {
		t.Fatalf("evaluation %+v, want a fresh decision from the shadow tank", ev)
	}
	if err := rs.stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	rows := rs.decisions()
	if len(rows) == 0 || rows[0].Mode != "dry-run" || rows[0].Reason != ev.Decision.Reason {
		t.Errorf("stored decisions %+v, want dry-run with the reason %q", rows, ev.Decision.Reason)
	}
	onlyReads(t, plug, 0)
}

// TestFirstEvaluationWaitsForTheFirstRead: after downtime the stored samples are old; the first
// evaluation must come after the collector's first read, or it would be stale and not stored.
func TestFirstEvaluationWaitsForTheFirstRead(t *testing.T) {
	plug := newFakePlug(t)
	rs := startService(t, plug, synth.Default(serviceT0.Add(-12*time.Hour), serviceT0.Add(-time.Hour)).Samples())
	st := rs.waitDecision("first evaluation", func(statusView) bool { return true })
	if st.Evaluation.Stale {
		t.Errorf("first evaluation is stale: it ran before the collector's first sample")
	}
	if err := rs.stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if rows := rs.decisions(); len(rows) == 0 {
		t.Errorf("no stored decision from the first evaluation")
	}
}

// TestNewServiceHoldsAReadOnlyPlug (review M12): the service that run builds can only read the
// plug; not even a type assertion reaches SetOn.
func TestNewServiceHoldsAReadOnlyPlug(t *testing.T) {
	cfg := serviceConfig()
	svc := newService(cfg, nil, nil, "k", env{now: time.Now, loc: time.UTC}, slog.New(slog.DiscardHandler))
	if _, ok := svc.plug.(meross.Switcher); ok {
		t.Fatal("run's service holds a plug that can be asserted to a Switcher")
	}
	if svc.pollEvery != cfg.Plug.PollInterval || svc.evalEvery != evaluateEvery || svc.window != evaluateWindow {
		t.Errorf("service timing %v %v %v, want the configured poll interval, %v and %v", svc.pollEvery, svc.evalEvery, svc.window, evaluateEvery, evaluateWindow)
	}
}

func TestRunningEstimateReportsOpenCycle(t *testing.T) {
	plug := newFakePlug(t)
	rs := startService(t, plug, history())
	decision := rs.waitDecision("current decision", func(statusView) bool { return true }).Evaluation.Decision
	if !decision.Uncertain || decision.Uncertainty != "heating" {
		t.Fatalf("open cycle: %+v", decision)
	}
	state, err := rs.st.LatestEstimate(t.Context())
	if err != nil || !state.At.Equal(decision.At) || state.Uncertainty != "heating" || state.TankC != *decision.TankC {
		t.Fatalf("checkpoint: %+v %v", state, err)
	}
	plug.idle.Store(true)
	rs.waitDecision("cutoff clears uncertainty before the next timer", func(s statusView) bool {
		return !s.Evaluation.Decision.Uncertain && s.Evaluation.Decision.At.After(decision.At)
	})
	if err := rs.stop(); err != nil {
		t.Fatal(err)
	}
	onlyReads(t, plug, 0)
}

func TestRecentSampleExpiresAfterFailedStartupRead(t *testing.T) {
	plug := newFakePlug(t)
	plug.failNext = 1 << 30
	rs := startService(t, plug, history())
	first := rs.waitDecision("recent stored sample", func(statusView) bool { return true })
	if first.Evaluation.Stale {
		t.Fatal("recent sample was stale on startup")
	}
	rs.waitDecision("stale input without waiting for the evaluation timer", func(s statusView) bool {
		return s.Evaluation.Stale
	})
	if err := rs.stop(); err != nil {
		t.Fatal(err)
	}
	if rows := rs.decisions(); len(rows) != 1 {
		t.Fatalf("want only the fresh startup decision, got %d", len(rows))
	}
	onlyReads(t, plug, 0)
}

func TestDryRunExtraShowers(t *testing.T) {
	plug := newFakePlug(t)
	plug.idle.Store(true)
	rs := startService(t, plug, history())
	rs.waitDecision("initial decision", func(s statusView) bool { return s.Evaluation.Decision.NeedReason == "giorno" })
	for _, body := range []string{`{"count":1}`, `{"count":0}`} {
		if code, _ := rs.call(http.MethodPut, "/v1/extra-showers", body); code != 200 {
			t.Fatalf("reservation: %d", code)
		}
		want := "docce extra"
		if body == `{"count":0}` {
			want = "giorno"
		}
		rs.waitDecision(want, func(s statusView) bool { return s.Evaluation.Decision.NeedReason == want })
	}
	if err := rs.stop(); err != nil {
		t.Fatal(err)
	}
	onlyReads(t, plug, 2)
}

func TestDryRunShowerChange(t *testing.T) {
	plug := newFakePlug(t)
	plug.idle.Store(true)
	rs := startService(t, plug, history())
	rs.waitDecision("initial decision", func(s statusView) bool { return s.Evaluation.Decision.NeedReason == "giorno" })
	if code, _ := rs.call(http.MethodPut, "/v1/settings/at-home", `{"on":true}`); code != 200 {
		t.Fatal("setup failed")
	}
	wait := func(reason string) {
		rs.waitDecision(reason, func(s statusView) bool { return s.Evaluation.Decision.NeedReason == reason })
	}
	wait("base")
	code, raw := rs.call(http.MethodGet, "/v1/showers", "")
	var a engine.Agenda
	if code != 200 || json.Unmarshal(raw, &a) != nil || len(a.Windows) == 0 {
		t.Fatal("missing windows")
	}
	w := a.Windows[0]
	req, err := json.Marshal(map[string]any{"action": "cancel", "start": w.Start, "end": w.End, "remaining": w.Remaining})
	if err != nil {
		t.Fatal(err)
	}
	code, raw = rs.call(http.MethodPut, "/v1/shower-changes", string(req))
	var change engine.ChangePlan
	if code != 200 || json.Unmarshal(raw, &change) != nil || change.ID <= 0 {
		t.Fatalf("cancel failed %d", code)
	}
	wait("riserva ridotta")
	if code, _ := rs.call(http.MethodPut, "/v1/shower-changes", fmt.Sprintf(`{"action":"restore","id":%d}`, change.ID)); code != 200 {
		t.Fatal("restore failed")
	}
	wait("base")
	if err := rs.stop(); err != nil {
		t.Fatal(err)
	}
	onlyReads(t, plug, 2)
}
