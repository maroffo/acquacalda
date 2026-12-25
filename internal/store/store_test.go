// ABOUTME: Tests for the service SQLite store on temporary databases
// ABOUTME: Covers schema setup, samples, calendar events, at-home intervals, overrides, decisions and errors

package store

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
)

var t0 = time.Unix(1_800_000_000, 0)

func at(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

func f64(v float64) *float64 { return &v }

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "service.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

func TestOpenCreatesParentDirectoryWithWAL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "acquacalda")
	s, err := Open(filepath.Join(dir, "service.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("parent directory not created: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("parent directory mode = %o, want 700", perm)
	}
	var mode string
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
	var timeout int
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if timeout <= 0 {
		t.Errorf("busy_timeout = %d, want > 0", timeout)
	}
}

func TestOpenPathWithSpaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Application Support", "service.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.InsertSample(t.Context(), Sample{At: t0, On: true, PowerW: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("database not at the literal path: %v", err)
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InsertSample(t.Context(), Sample{At: t0, On: true, PowerW: 1240}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s.Close() }()
	got, ok, err := s.LatestSample(t.Context())
	if err != nil || !ok || got.PowerW != 1240 {
		t.Errorf("after reopen LatestSample = %+v, %v, %v", got, ok, err)
	}
}

func TestSamples(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()

	if _, ok, err := s.LatestSample(ctx); err != nil || ok {
		t.Fatalf("empty store LatestSample ok=%v err=%v, want ok=false", ok, err)
	}

	in := []Sample{
		{At: at(2), On: true, PowerW: 0.5, VoltageV: f64(230.1), CurrentA: f64(0.01)},
		{At: at(0), On: true, PowerW: 1240, VoltageV: f64(229.5), CurrentA: f64(5.4)},
		{At: at(1), On: false, PowerW: 0},
		{At: at(3), On: true, PowerW: 1238},
	}
	for _, x := range in {
		if err := s.InsertSample(ctx, x); err != nil {
			t.Fatalf("InsertSample: %v", err)
		}
	}

	got, err := s.Samples(ctx, at(0), at(3))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("Samples([0,3)) returned %d, want 3 (end excluded)", len(got))
	}
	for i, want := range []time.Time{at(0), at(1), at(2)} {
		if !got[i].At.Equal(want) {
			t.Errorf("sample %d at %v, want %v (ordered)", i, got[i].At, want)
		}
	}
	if !got[0].On || got[0].PowerW != 1240 || got[0].VoltageV == nil || *got[0].VoltageV != 229.5 || *got[0].CurrentA != 5.4 {
		t.Errorf("sample 0 = %+v", got[0])
	}
	if got[1].On || got[1].VoltageV != nil || got[1].CurrentA != nil {
		t.Errorf("sample 1 = %+v, want off with NULL voltage and current", got[1])
	}

	latest, ok, err := s.LatestSample(ctx)
	if err != nil || !ok || !latest.At.Equal(at(3)) || latest.PowerW != 1238 {
		t.Errorf("LatestSample = %+v, %v, %v", latest, ok, err)
	}
}

func TestInsertSampleSameSecondReplaces(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.InsertSample(ctx, Sample{At: t0, On: true, PowerW: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertSample(ctx, Sample{At: t0.Add(300 * time.Millisecond), On: false, PowerW: 2}); err != nil {
		t.Fatalf("second sample in the same second: %v", err)
	}
	got, err := s.Samples(ctx, t0, t0.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].On || got[0].PowerW != 2 {
		t.Errorf("Samples = %+v, want the later sample only", got)
	}
}

func TestReplaceEvents(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()

	first := []Event{
		{Title: "before", Start: at(-120), End: at(-60)},
		{Title: "straddles start", Start: at(-30), End: at(30)},
		{Title: "inside", Start: at(60), End: at(90)},
		{Title: "after", Start: at(600), End: at(660)},
	}
	if err := s.ReplaceEvents(ctx, at(-1000), at(1000), first); err != nil {
		t.Fatalf("ReplaceEvents: %v", err)
	}

	got, err := s.Events(ctx, at(0), at(120))
	if err != nil {
		t.Fatal(err)
	}
	if titles := eventTitles(got); !slices.Equal(titles, []string{"straddles start", "inside"}) {
		t.Errorf("Events([0,120)) = %v", titles)
	}

	second := []Event{{Title: "replacement", Start: at(10), End: at(20)}}
	if err := s.ReplaceEvents(ctx, at(0), at(120), second); err != nil {
		t.Fatalf("second ReplaceEvents: %v", err)
	}
	got, err = s.Events(ctx, at(-1000), at(1000))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"before", "replacement", "after"}
	if titles := eventTitles(got); !slices.Equal(titles, want) {
		t.Errorf("after replace Events = %v, want %v", titles, want)
	}
	if !got[1].Start.Equal(at(10)) || !got[1].End.Equal(at(20)) {
		t.Errorf("replacement event = %+v", got[1])
	}
}

func TestReplaceEventsEmptyClearsInterval(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.ReplaceEvents(ctx, at(0), at(60), []Event{{Title: "x", Start: at(10), End: at(20)}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceEvents(ctx, at(0), at(60), nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.Events(ctx, at(0), at(60))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("Events = %+v, want none", got)
	}
}

func TestReplaceEventsDuplicateInput(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	e := Event{Title: "dup", Start: at(10), End: at(20)}
	if err := s.ReplaceEvents(ctx, at(0), at(60), []Event{e, e}); err != nil {
		t.Fatalf("duplicate events must not fail: %v", err)
	}
	got, err := s.Events(ctx, at(0), at(60))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Errorf("got %d events, want 1", len(got))
	}
}

func TestReplaceEventsRejectsBadInputWithoutChanges(t *testing.T) {
	cases := []struct {
		name     string
		from, to time.Time
		events   []Event
	}{
		{"empty interval", at(60), at(60), nil},
		{"reversed interval", at(60), at(0), nil},
		{"event ends before it starts", at(0), at(60), []Event{{Title: "bad", Start: at(20), End: at(10)}}},
		{"zero-length event", at(0), at(60), []Event{{Title: "bad", Start: at(20), End: at(20)}}},
		{"event outside the interval", at(0), at(60), []Event{
			{Title: "ok", Start: at(10), End: at(20)},
			{Title: "outside", Start: at(100), End: at(120)},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			kept := Event{Title: "kept", Start: at(30), End: at(40)}
			if err := s.ReplaceEvents(ctx, at(0), at(60), []Event{kept}); err != nil {
				t.Fatal(err)
			}
			if err := s.ReplaceEvents(ctx, tc.from, tc.to, tc.events); err == nil {
				t.Fatal("want error")
			}
			got, err := s.Events(ctx, at(-1000), at(1000))
			if err != nil {
				t.Fatal(err)
			}
			if titles := eventTitles(got); !slices.Equal(titles, []string{"kept"}) {
				t.Errorf("a rejected replace changed the events: %v", titles)
			}
		})
	}
}

func eventTitles(events []Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Title
	}
	return out
}

func TestAtHomeIntervals(t *testing.T) {
	type change struct {
		minute int
		on     bool
	}
	type span struct{ start, end int }
	cases := []struct {
		name    string
		changes []change
		want    []span
	}{
		{"never set", nil, nil},
		{"on before the range", []change{{-10, true}}, []span{{0, 100}}},
		{"off before the range", []change{{-10, false}}, nil},
		{"set exactly at from", []change{{0, true}}, []span{{0, 100}}},
		{"on then off inside", []change{{10, true}, {40, false}}, []span{{10, 40}}},
		{"on before, off inside", []change{{-5, true}, {20, false}}, []span{{0, 20}}},
		{"repeated on merges", []change{{10, true}, {20, true}, {30, false}}, []span{{10, 30}}},
		{"two intervals", []change{{10, true}, {20, false}, {50, true}, {60, false}}, []span{{10, 20}, {50, 60}}},
		{"on at the end of the range excluded", []change{{100, true}}, nil},
		{"change after the range ignored", []change{{10, true}, {150, false}}, []span{{10, 100}}},
		{"same second, latest wins", []change{{10, true}, {10, false}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			for _, c := range tc.changes {
				if err := s.SetAtHome(ctx, at(c.minute), c.on, time.Time{}); err != nil {
					t.Fatalf("SetAtHome: %v", err)
				}
			}
			got, err := s.AtHomeIntervals(ctx, at(0), at(100))
			if err != nil {
				t.Fatalf("AtHomeIntervals: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %d intervals %+v, want %+v", len(got), got, tc.want)
			}
			for i, w := range tc.want {
				if !got[i].Start.Equal(at(w.start)) || !got[i].End.Equal(at(w.end)) {
					t.Errorf("interval %d = [%v, %v), want minutes [%d, %d)", i, got[i].Start, got[i].End, w.start, w.end)
				}
			}
		})
	}
}

func TestOverrides(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.AddOverride(ctx, at(0), at(120), "heat-now"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOverride(ctx, at(300), at(420), "phone"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOverride(ctx, at(0), at(60), "heat-now"); err != nil {
		t.Fatalf("same start and source must update: %v", err)
	}

	got, err := s.Overrides(ctx, at(30), at(310))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("Overrides = %+v, want 2", got)
	}
	if got[0].Source != "heat-now" || !got[0].Start.Equal(at(0)) || !got[0].End.Equal(at(60)) {
		t.Errorf("override 0 = %+v, want heat-now [0, 60)", got[0])
	}
	if got[1].Source != "phone" {
		t.Errorf("override 1 = %+v", got[1])
	}

	none, err := s.Overrides(ctx, at(60), at(300))
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Errorf("Overrides([60,300)) = %+v, want none (half-open)", none)
	}
}

func TestAddOverrideRejectsBadInput(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.AddOverride(ctx, at(10), at(10), "x"); err == nil {
		t.Error("empty override accepted")
	}
	if err := s.AddOverride(ctx, at(10), at(5), "x"); err == nil {
		t.Error("reversed override accepted")
	}
	if err := s.AddOverride(ctx, at(0), at(5), " "); err == nil {
		t.Error("override without source accepted")
	}
}

func TestInsertDecision(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	floor := 2
	full := Decision{At: at(0), Mode: "dry-run", DesiredOn: true, Reason: "below required", TankC: f64(55.5), RequiredC: f64(60), Showers: f64(1.4), Floor: &floor}
	bare := Decision{At: at(1), Mode: "dry-run", DesiredOn: false, Reason: "night window"}
	for _, d := range []Decision{full, bare} {
		if err := s.InsertDecision(ctx, d); err != nil {
			t.Fatalf("InsertDecision: %v", err)
		}
	}

	rows, err := s.db.QueryContext(ctx, `SELECT ts, mode, desired_on, reason, tank_c, required_c, showers, floor FROM decisions ORDER BY ts`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var ts, desired int64
		var mode, reason string
		var tank, req, showers *float64
		var fl *int64
		if err := rows.Scan(&ts, &mode, &desired, &reason, &tank, &req, &showers, &fl); err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join([]string{
			time.Unix(ts, 0).Sub(t0).String(), mode, strconv.FormatBool(desired == 1), reason,
			ptrStr(tank), ptrStr(req), ptrStr(showers), intPtrStr(fl),
		}, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"0s|dry-run|true|below required|55.5|60|1.4|2",
		"1m0s|dry-run|false|night window|nil|nil|nil|nil",
	}
	if !slices.Equal(got, want) {
		t.Errorf("decisions =\n%v\nwant\n%v", got, want)
	}
}

func ptrStr(p *float64) string {
	if p == nil {
		return "nil"
	}
	return strconv.FormatFloat(*p, 'g', -1, 64)
}

func intPtrStr(p *int64) string {
	if p == nil {
		return "nil"
	}
	return strconv.FormatInt(*p, 10)
}

func TestLogError(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.LogError(ctx, at(0), "plug unreachable"); err != nil {
		t.Fatal(err)
	}
	if err := s.LogError(ctx, at(0), "plug unreachable again"); err != nil {
		t.Fatalf("two errors in the same second must both be kept: %v", err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM errors WHERE ts = ?`, t0.Unix()).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("errors rows = %d, want 2", n)
	}
}

// TestEventBoundaries (review R9): an event that only touches the interval, ending exactly at
// from or starting exactly at to, is outside it for queries, replacement and validation.
func TestEventBoundaries(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	all := []Event{
		{Title: "ends at from", Start: at(-30), End: at(0)},
		{Title: "inside", Start: at(10), End: at(20)},
		{Title: "starts at to", Start: at(60), End: at(90)},
	}
	if err := s.ReplaceEvents(ctx, at(-100), at(100), all); err != nil {
		t.Fatal(err)
	}
	got, err := s.Events(ctx, at(0), at(60))
	if err != nil {
		t.Fatal(err)
	}
	if titles := eventTitles(got); !slices.Equal(titles, []string{"inside"}) {
		t.Errorf("Events([0, 60)) = %v, want only the inside event", titles)
	}

	if err := s.ReplaceEvents(ctx, at(0), at(60), []Event{{Title: "new", Start: at(30), End: at(40)}}); err != nil {
		t.Fatal(err)
	}
	got, err = s.Events(ctx, at(-100), at(100))
	if err != nil {
		t.Fatal(err)
	}
	if titles := eventTitles(got); !slices.Equal(titles, []string{"ends at from", "new", "starts at to"}) {
		t.Errorf("after replacing [0, 60): %v, want the touching events kept", titles)
	}

	for _, e := range []Event{all[0], all[2]} {
		if err := s.ReplaceEvents(ctx, at(0), at(60), []Event{e}); err == nil {
			t.Errorf("event %q only touches [0, 60): want a validation error", e.Title)
		}
	}
}

func TestEstimateSurvivesRestartAndRollsBackWithDecision(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	d := Decision{At: at(1), Mode: "dry-run", TankC: f64(61), DesiredOn: true}
	if err = s.InsertDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LatestEstimate(ctx); err != nil || !got.At.IsZero() {
		t.Fatalf("legacy rows are not checkpoints: %+v %v", got, err)
	}
	d.At = at(2)
	d.Estimate = &Estimate{MeterCutoff: at(0), LastCutoff: at(-1), Uncertainty: "heating"}
	if err = s.InsertDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	got, err := s.LatestEstimate(ctx)
	if err != nil || !got.At.Equal(at(2)) || got.TankC != 61 || !got.On || got.Uncertainty != "heating" || !got.MeterCutoff.Equal(at(0)) || !got.LastCutoff.Equal(at(-1)) {
		t.Fatalf("restart: %+v %v", got, err)
	}
	d.TankC = f64(58)
	d.DesiredOn = false
	if err = s.InsertDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DROP TABLE estimate_state"); err != nil {
		t.Fatal(err)
	}
	d.At = at(3)
	if err = s.InsertDecision(ctx, d); err == nil {
		t.Fatal("expected write failure")
	}
	var total int
	var last float64
	if err = s.db.QueryRow("SELECT count(*), min(tank_c) FROM decisions").Scan(&total, &last); err != nil || total != 2 || last != 58 {
		t.Fatalf("decision rollback: %v %v %v", total, last, err)
	}
}

func TestExtraHistory(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	x := schedule.Extra{Created: at(1), Start: at(30), End: at(150), Count: 1, Target: 3}
	if err := s.SetExtra(ctx, x); err != nil {
		t.Fatal(err)
	}
	y := schedule.Extra{Created: at(10), Start: at(10), End: at(130), Count: 2, Target: 4}
	if err := s.SetExtra(ctx, y); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExtra(ctx, schedule.Extra{Created: at(40)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ from, to, n int }{{0, 1, 0}, {1, 10, 1}, {5, 15, 2}, {10, 40, 1}, {40, 100, 0}} {
		xs, err := s.Extras(ctx, at(tc.from), at(tc.to))
		if err != nil || len(xs) != tc.n {
			t.Fatalf("%+v: %v %v", tc, xs, err)
		}
		if tc.n == 2 && (!xs[0].Retired.Equal(at(10)) || !xs[1].Retired.Equal(at(40)) || !xs[0].Start.Equal(x.Start) || xs[1].Target != 4) {
			t.Fatal("history lost")
		}
	}
}

func TestShowerChanges(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	x := schedule.Change{Created: at(0), Start: at(2), End: at(9), To: at(20)}
	id, err := s.AddChange(ctx, x)
	if err != nil {
		t.Fatal(err)
	}
	x.To = time.Time{}
	second, err := s.AddChange(ctx, x)
	if err != nil || id == second {
		t.Fatal("independent changes must have distinct IDs")
	}
	xs, err := s.Changes(ctx, at(10), at(15))
	if err != nil || len(xs) != 1 || xs[0].ID != id || !xs[0].To.Equal(at(20)) {
		t.Fatal("expected only postponed reservation")
	}
	ok, err := s.RestoreChange(ctx, id, at(5))
	if err != nil || !ok {
		t.Fatal("restore failed")
	}
	xs, err = s.Changes(ctx, at(5), at(30))
	if err != nil || len(xs) != 1 || xs[0].ID != second || !xs[0].To.IsZero() {
		t.Fatal("wrong change restored")
	}
	xs, err = s.Changes(ctx, at(0), at(30))
	if err != nil || len(xs) != 2 || !xs[0].Known(at(4)) || xs[0].Known(at(5)) {
		t.Fatal("history lost")
	}
	if ok, err := s.RestoreChange(ctx, second, at(10)); err != nil || ok {
		t.Fatal("expired change restored")
	}
}

func TestAtHomeExpiryPersistsAndCanBeReplaced(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "home.sqlite")
	open := func() *Store {
		t.Helper()
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	s := open()
	set := func(minute int, on bool, end time.Time) {
		t.Helper()
		if err := s.SetAtHome(ctx, at(minute), on, end); err != nil {
			t.Fatal(err)
		}
	}
	set(0, true, at(10))
	set(5, true, at(30))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer func() { _ = s.Close() }()
	check := func(minute int, want bool, until time.Time) {
		t.Helper()
		on, end, err := s.AtHome(ctx, at(minute))
		if err != nil || on != want || !end.Equal(until) {
			t.Fatalf("minute %d got %t %v %v", minute, on, end, err)
		}
	}
	check(12, true, at(30))
	set(13, true, at(20))
	check(14, true, at(20))
	check(20, false, time.Time{})
	set(22, true, at(40))
	set(23, false, time.Time{})
	set(24, true, time.Time{})
	check(25, true, time.Time{})
	check(41, true, time.Time{})
	ivs, err := s.AtHomeIntervals(ctx, at(0), at(60))
	if err != nil || len(ivs) != 3 || !ivs[0].End.Equal(at(20)) || !ivs[1].Start.Equal(at(22)) || !ivs[1].End.Equal(at(23)) || !ivs[2].Start.Equal(at(24)) || !ivs[2].End.Equal(at(60)) {
		t.Fatalf("history changed: %v %v", ivs, err)
	}
}

func TestCompletedShowerCheckpoint(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "service.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	save := func(s Estimate) {
		t.Helper()
		if err := db.InsertDecision(ctx, Decision{At: s.At, TankC: &s.TankC, Estimate: &s}); err != nil {
			t.Fatal(err)
		}
	}
	add := func(before, liters int, want bool) {
		t.Helper()
		ok, err := db.ReportShower(ctx, at(1), before, liters)
		if err != nil || ok != want {
			t.Fatalf("report: %v %v", ok, err)
		}
	}
	add(0, 40, false)
	s := Estimate{At: at(2), MeterCutoff: at(1), LastCutoff: at(1), TankC: 70}
	save(s)
	add(0, 40, true)
	add(0, 40, false)
	add(0, 65, false)
	// A decision already in flight must not overwrite an incoming report.
	save(s)
	s, err = db.LatestEstimate(ctx)
	if err != nil || s.ReportedLiters != 40 || s.AppliedLiters != 0 {
		t.Fatal("missing pending shower", err)
	}
	s.AppliedLiters, s.AppliedWh = 40, 980
	s.TankC = 58
	save(s)
	add(40, 85, true)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err = db.LatestEstimate(ctx)
	if err != nil || s.ReportedLiters != 125 || s.AppliedLiters != 40 || s.AppliedWh != 980 || s.TankC != 58 {
		t.Fatal("missing correction across restart", err)
	}
	save(Estimate{At: at(3), MeterCutoff: at(3), LastCutoff: at(1), TankC: 61})
	add(125, 40, false)
	s, err = db.LatestEstimate(ctx)
	if err != nil || s.ReportedLiters != 0 || s.AppliedWh != 0 {
		t.Fatal("report crossed cutoff", err)
	}
}

func TestTrialIsOneShot(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "trial.sqlite")
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if x, err := s.Trial(ctx); err != nil || x.Phase != "" {
		t.Fatal(x, err)
	}
	if err := s.ArmTrial(ctx, t0); err != nil {
		t.Fatal(err)
	}
	x, err := s.Trial(ctx)
	if err != nil || x.Phase != Waiting || !x.Requested.Equal(t0) {
		t.Fatal(x, err)
	}
	x.Started, x.Phase, x.Off, x.Pending = at(10), Active, true, true
	if err := s.SaveTrial(ctx, x); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if s.ArmTrial(ctx, at(12)) == nil {
		t.Fatal("trial extended")
	}
	y, err := s.Trial(ctx)
	if err != nil || !y.Off || !y.Pending || !y.End().Equal(at(10).Add(360*time.Hour)) {
		t.Fatal(y, err)
	}
	y.Phase = Finished
	if err := s.SaveTrial(ctx, y); err != nil {
		t.Fatal(err)
	}
	if s.ArmTrial(ctx, at(30)) == nil || s.SaveTrial(ctx, x) == nil {
		t.Fatal("trial resumed")
	}
}
