// ABOUTME: Tests for the local HTTP API with httptest, a temporary store, a fake termometri and a fixed clock
// ABOUTME: Covers every endpoint, input validation, JSON errors, the Host, Origin and Sec-Fetch-Site guard, one report at a time, the calendar cap and server timeouts

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/synth"
	"github.com/maroffo/acquacalda/internal/termometri"
)

var monday = time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)

func hm(h, m int) time.Time {
	return monday.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

func testConfig() config.Config {
	return config.Config{
		Mode:       config.ModeDryRun,
		Listen:     "127.0.0.1:8765",
		Termometri: config.Termometri{OutdoorSensorID: "outdoor-test", FallbackInletC: 5},
		Tank:       config.Tank{Liters: 80, HeaterW: 1240, CutoffC: 90, AmbientC: 18, LossWAtCutoff: 60, UsableFraction: 0.85, ThermostatBandK: 3},
		Shower:     config.Shower{Liters: 65, MixC: 38, MinUsefulC: 40, BaseCount: 2},
		Schedule: config.Schedule{
			Night: config.Window{Start: config.Clock{Hour: 23}, End: config.Clock{Hour: 6}},
			Day: config.DayWindow{
				Start: config.Clock{Hour: 8}, End: config.Clock{Hour: 16, Minute: 20},
				Weekdays: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
			},
			WeeklyFullCharge: config.WeeklyCharge{Weekday: time.Sunday, Start: config.Clock{Hour: 15}, MaxDuration: 8 * time.Hour},
			ManualOverride:   2 * time.Hour,
			HysteresisK:      3,
			PreheatMargin:    10 * time.Minute,
			Horizon:          24 * time.Hour,
		},
		Calendar:        config.Calendar{VacationTitle: "Vacanza"},
		TariffEURPerKWh: 0.30,
	}
}

type fakeWeather struct {
	points []termometri.Point
	hours  []termometri.WeatherHour
	err    error
}

func (f *fakeWeather) OutdoorSeries(_ context.Context, _ string, from, to time.Time) ([]termometri.Point, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []termometri.Point
	for _, p := range f.points {
		if !p.At.Before(from) && p.At.Before(to) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeWeather) WeatherHours(_ context.Context, from, to time.Time) ([]termometri.WeatherHour, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []termometri.WeatherHour
	for _, h := range f.hours {
		if !h.Hour.Before(from) && h.Hour.Before(to) {
			out = append(out, h)
		}
	}
	return out, nil
}

func f64(v float64) *float64 { return &v }

var testToken = strings.Repeat("a", 64)

type harness struct {
	t       *testing.T
	store   *store.Store
	cache   *engine.Cache
	weather *fakeWeather
	now     time.Time
	changed atomic.Int32
	srv     *Server
	logs    bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "acquacalda.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := &harness{t: t, store: st, cache: &engine.Cache{}, weather: &fakeWeather{}, now: hm(12, 0)}
	h.srv = New(Options{
		Token:    testToken,
		Config:   testConfig(),
		Store:    st,
		Weather:  h.weather,
		Cache:    h.cache,
		Now:      func() time.Time { return h.now },
		Location: time.UTC,
		Changed:  func() { h.changed.Add(1) },
		Log:      slog.New(slog.NewTextHandler(&h.logs, nil)),
	})
	return h
}

// fill stores always-on samples from midnight to noon on Monday.
func (h *harness) fill() []store.Sample {
	h.t.Helper()
	sc := synth.Default(monday, hm(12, 0))
	sc.Draws = []cycles.Draw{{At: hm(7, 0), EnergyWh: 2000}}
	samples := sc.Samples()
	for _, x := range samples {
		if err := h.store.InsertSample(h.t.Context(), x); err != nil {
			h.t.Fatal(err)
		}
	}
	return samples
}

type response struct {
	status int
	header http.Header
	body   []byte
}

func (h *harness) do(method, target string, body string, edit ...func(*http.Request)) response {
	h.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(h.t.Context(), method, target, rd)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Host = "127.0.0.1:8765"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, e := range edit {
		e(req)
	}
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		h.t.Errorf("%s %s: Content-Type %q, want JSON", method, target, ct)
	}
	return response{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
}

func decode[T any](t *testing.T, r response) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(r.body, &v); err != nil {
		t.Fatalf("decode %s: %v", r.body, err)
	}
	return v
}

func wantError(t *testing.T, r response, status int, fragment string) {
	t.Helper()
	if r.status != status {
		t.Fatalf("status %d (%s), want %d", r.status, r.body, status)
	}
	e := decode[struct {
		Error string `json:"error"`
	}](t, r)
	if e.Error == "" || !strings.Contains(e.Error, fragment) {
		t.Errorf("error %q, want it to mention %q", e.Error, fragment)
	}
}

func TestStatus(t *testing.T) {
	h := newHarness(t)
	samples := h.fill()
	tank := 63.5
	h.cache.Set(engine.Result{
		EnoughData: true,
		Start:      hm(4, 50),
		End:        samples[len(samples)-1].At,
		Decision:   &engine.Decision{TankC: f64(75)},
	})
	h.cache.SetCurrent(&engine.Decision{
		At: hm(11, 59), On: false, Reason: "fascia di risparmio",
		TankC: &tank, Showers: f64(2.1), Need: 0, NeedReason: "giorno",
	})

	r := h.do(http.MethodGet, "/v1/status", "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[Status](t, r)
	if got.Mode != "dry-run" || !got.Now.Equal(h.now) {
		t.Errorf("mode %q now %v", got.Mode, got.Now)
	}
	last := samples[len(samples)-1]
	if got.Plug == nil || !got.Plug.At.Equal(last.At) || got.Plug.On != last.On || got.Plug.PowerW != last.PowerW {
		t.Errorf("plug = %+v, want the latest sample %+v", got.Plug, last)
	}
	ev := got.Evaluation
	if ev == nil || !ev.EnoughData || ev.Decision == nil || ev.Decision.Reason != "fascia di risparmio" ||
		*ev.Decision.TankC != 63.5 || *ev.Decision.Showers != 2.1 || ev.Decision.NeedReason != "giorno" {
		t.Errorf("evaluation = %+v, want the cached decision", ev)
	}
	if want := engine.EnergyWh(samples) / 1000; math.Abs(got.Today.KWh-want) > 1e-9 || math.Abs(got.Today.EUR-want*0.30) > 1e-9 {
		t.Errorf("today = %+v, want %.4f kWh since midnight", got.Today, want)
	}
}

// TestStatusStale (review M5): a stale decision is flagged in the status.
func TestStatusStale(t *testing.T) {
	for _, stale := range []bool{false, true} {
		h := newHarness(t)
		h.cache.SetCurrent(&engine.Decision{At: hm(11, 59), Reason: "pronto", Stale: stale})
		got := decode[Status](t, h.do(http.MethodGet, "/v1/status", ""))
		if got.Evaluation == nil || got.Evaluation.Stale != stale || got.Evaluation.Decision.Stale != stale {
			t.Errorf("evaluation %+v, want stale %v", got.Evaluation, stale)
		}
	}
}

func TestStatusWithoutData(t *testing.T) {
	h := newHarness(t)
	r := h.do(http.MethodGet, "/v1/status", "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[Status](t, r)
	if got.Plug != nil || got.Evaluation != nil || got.Today.KWh != 0 {
		t.Errorf("status = %+v, want no plug, no evaluation, zero energy", got)
	}
	if !strings.Contains(string(r.body), `"plug":null`) || !strings.Contains(string(r.body), `"evaluation":null`) {
		t.Errorf("body %s, want explicit nulls", r.body)
	}
}

func TestCycles(t *testing.T) {
	h := newHarness(t)
	h.fill()
	r := h.do(http.MethodGet, "/v1/cycles?from="+hm(6, 0).Format(time.RFC3339)+"&to="+hm(12, 0).Format(time.RFC3339), "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[struct {
		From   time.Time      `json:"from"`
		To     time.Time      `json:"to"`
		Cycles []engine.Cycle `json:"cycles"`
	}](t, r)
	if !got.From.Equal(hm(6, 0)) || !got.To.Equal(hm(12, 0)) || len(got.Cycles) == 0 {
		t.Fatalf("got %+v, want the period echoed and some cycles", got)
	}
	var drawn bool
	for _, c := range got.Cycles {
		if c.Start.Before(hm(6, 0)) {
			t.Errorf("cycle at %v before from", c.Start)
		}
		drawn = drawn || c.DrawKWh > 1.5
	}
	if !drawn {
		t.Errorf("cycles %+v, want the 07:00 draw", got.Cycles)
	}

	// Default period: the last 24 hours.
	if r := h.do(http.MethodGet, "/v1/cycles", ""); r.status != http.StatusOK {
		t.Errorf("default period: status %d: %s", r.status, r.body)
	}
}

func TestQueryValidation(t *testing.T) {
	h := newHarness(t)
	tests := []struct {
		target   string
		fragment string
	}{
		{"/v1/cycles?from=yesterday", "from"},
		{"/v1/cycles?from=yesterday", "2026-12-19T07:00:00Z"},
		{"/v1/cycles?from=2030-01-07T06:00:00+01:00", "%2B"}, // an unencoded + reads as a space
		{"/v1/cycles?to=2030-01-07", "to"},
		{"/v1/cycles?from=2030-01-07T10:00:00Z&to=2030-01-07T09:00:00Z", "prima"},
		{"/v1/cycles?from=2029-01-01T00:00:00Z&to=2030-01-01T00:00:00Z", "giorni"},
		{"/v1/series?step=abc", "step"},
		{"/v1/series?step=10s", "step"},
		{"/v1/series?from=2030-01-01T00:00:00Z&to=2030-01-31T00:00:00Z&step=1m", "punti"},
		{"/v1/report?from=2029-01-01T00:00:00Z&to=2030-01-01T00:00:00Z", "giorni"},
	}
	for _, tc := range tests {
		t.Run(tc.target, func(t *testing.T) {
			wantError(t, h.do(http.MethodGet, tc.target, ""), http.StatusBadRequest, tc.fragment)
		})
	}
}

// TestEncodedOffset (review M6): an offset written as %2B in the query is accepted.
func TestEncodedOffset(t *testing.T) {
	h := newHarness(t)
	r := h.do(http.MethodGet, "/v1/cycles?from=2030-01-07T06:00:00%2B01:00&to=2030-01-07T13:00:00%2B01:00", "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[struct {
		From time.Time `json:"from"`
	}](t, r)
	if !got.From.Equal(hm(5, 0)) {
		t.Errorf("from %v, want 05:00 UTC", got.From)
	}
}

// TestSeriesOutdoorAge (review m16): an outdoor reading counts for at most two hours.
func TestSeriesOutdoorAge(t *testing.T) {
	h := newHarness(t)
	h.weather.points = []termometri.Point{{At: hm(6, 0), Celsius: 5}}
	got := decode[Series](t, h.do(http.MethodGet, "/v1/series?from="+hm(7, 30).Format(time.RFC3339)+"&to="+hm(8, 31).Format(time.RFC3339)+"&step=30m", ""))
	if len(got.Points) != 3 {
		t.Fatalf("%d points, want 3", len(got.Points))
	}
	for i, want := range []*float64{f64(5), f64(5), nil} { // 1.5 h, exactly 2 h, 2.5 h old
		if g := got.Points[i].OutdoorC; (g == nil) != (want == nil) || (g != nil && *g != *want) {
			t.Errorf("point %v outdoor %v, want %v", got.Points[i].At, g, want)
		}
	}
}

func TestSeries(t *testing.T) {
	h := newHarness(t)
	samples := h.fill()
	h.weather.points = []termometri.Point{{At: hm(8, 50), Celsius: 6.5}, {At: hm(9, 50), Celsius: 7}}
	h.weather.hours = []termometri.WeatherHour{
		{Hour: hm(9, 0), TempC: 7, CloudCover: f64(0.8), Precipitation: f64(0.4)},
		{Hour: hm(10, 0), TempC: 8, CloudCover: f64(0.2)},
	}
	tl := []engine.Point{{At: hm(9, 0), TankC: 70, On: false}, {At: hm(9, 5), TankC: 69.9, On: true}}
	h.cache.Set(engine.Result{EnoughData: true, Start: hm(9, 0), End: hm(10, 30), Timeline: tl})

	r := h.do(http.MethodGet, "/v1/series?from="+hm(8, 30).Format(time.RFC3339)+"&to="+hm(11, 0).Format(time.RFC3339)+"&step=30m", "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[Series](t, r)
	if got.StepSeconds != 1800 || len(got.Points) != 5 {
		t.Fatalf("step %d, %d points; want 1800 s and 5 points", got.StepSeconds, len(got.Points))
	}
	p := map[string]SeriesPoint{}
	for _, x := range got.Points {
		p[x.At.UTC().Format("15:04")] = x
	}

	var sum float64
	var n int
	for _, x := range samples {
		if !x.At.Before(hm(9, 0)) && x.At.Before(hm(9, 30)) {
			sum += x.PowerW
			n++
		}
	}
	if x := p["09:00"]; x.PowerW == nil || math.Abs(*x.PowerW-sum/float64(n)) > 1e-9 {
		t.Errorf("09:00 power %v, want the mean %.3f of the samples in the step", x.PowerW, sum/float64(n))
	}
	if x := p["08:30"]; x.OutdoorC != nil || x.CloudCover != nil || x.ShadowTankC != nil {
		t.Errorf("08:30 = %+v, want no outdoor reading yet, no weather hour, no shadow", x)
	}
	if x := p["09:00"]; x.OutdoorC == nil || *x.OutdoorC != 6.5 || x.CloudCover == nil || *x.CloudCover != 0.8 ||
		x.Precipitation == nil || *x.Precipitation != 0.4 || x.ShadowTankC == nil || *x.ShadowTankC != 70 || x.ShadowOn == nil || *x.ShadowOn {
		t.Errorf("09:00 = %+v, want outdoor 6.5, clouds 0.8, rain 0.4, shadow 70 °C off", x)
	}
	if x := p["09:30"]; x.ShadowTankC == nil || *x.ShadowTankC != 69.9 || !*x.ShadowOn {
		t.Errorf("09:30 = %+v, want the latest shadow point (09:05, on)", x)
	}
	if x := p["10:00"]; x.OutdoorC == nil || *x.OutdoorC != 7 || x.Precipitation != nil || *x.CloudCover != 0.2 {
		t.Errorf("10:00 = %+v, want outdoor 7, clouds 0.2, no rain value", x)
	}
	if x := p["10:30"]; x.ShadowTankC != nil {
		t.Errorf("10:30 = %+v, want no shadow after the shadow end", x)
	}
	if x, ok := p["11:00"]; ok {
		t.Errorf("point at the end of the period: %+v, want none (half-open)", x)
	}
}

func TestSeriesWeatherErrorIsAWarning(t *testing.T) {
	h := newHarness(t)
	h.fill()
	h.weather.err = errors.New("database is locked")
	r := h.do(http.MethodGet, "/v1/series?from="+hm(9, 0).Format(time.RFC3339)+"&to="+hm(10, 0).Format(time.RFC3339), "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[Series](t, r)
	if len(got.Warnings) == 0 || len(got.Points) != 12 || got.Points[0].PowerW == nil {
		t.Errorf("series = %+v, want power points with a weather warning", got)
	}
}

func TestReport(t *testing.T) {
	h := newHarness(t)
	h.fill()

	wantError(t, h.do(http.MethodGet, "/v1/report", ""), http.StatusServiceUnavailable, "valutazione")

	h.cache.Set(engine.Result{EnoughData: true, Samples: 42})
	if got := decode[engine.Result](t, h.do(http.MethodGet, "/v1/report", "")); got.Samples != 42 {
		t.Errorf("report without a period = %+v, want the cached evaluation", got)
	}

	r := h.do(http.MethodGet, "/v1/report?from="+monday.Format(time.RFC3339)+"&to="+hm(12, 0).Format(time.RFC3339), "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[engine.Result](t, r)
	if !got.EnoughData || !got.From.Equal(monday) || !got.To.Equal(hm(12, 0)) || len(got.Shadows) != 3 || got.Decision == nil {
		t.Errorf("report = from %v to %v enough %v shadows %d, want a fresh evaluation of the period", got.From, got.To, got.EnoughData, len(got.Shadows))
	}
}

// TestReportDecisionTime (review m15): a report decides at its end when that is in the past,
// at now otherwise.
func TestReportDecisionTime(t *testing.T) {
	h := newHarness(t)
	h.fill()
	for _, tc := range []struct{ to, want time.Time }{{hm(10, 0), hm(10, 0)}, {hm(13, 0), hm(12, 0)}} {
		got := decode[engine.Result](t, h.do(http.MethodGet, "/v1/report?from="+monday.Format(time.RFC3339)+"&to="+tc.to.Format(time.RFC3339), ""))
		if got.Decision == nil || !got.Decision.At.Equal(tc.want) {
			t.Errorf("report to %v: decision %+v, want it at %v", tc.to, got.Decision, tc.want)
		}
	}
}

// TestReportOneAtATime (review m3): a second on-demand evaluation is refused while one runs;
// the cached evaluation is still served.
func TestReportOneAtATime(t *testing.T) {
	h := newHarness(t)
	h.cache.Set(engine.Result{Samples: 7})
	h.srv.reportSlot <- struct{}{} // an evaluation is running
	wantError(t, h.do(http.MethodGet, "/v1/report?from="+monday.Format(time.RFC3339)+"&to="+hm(12, 0).Format(time.RFC3339), ""),
		http.StatusServiceUnavailable, "in corso")
	if got := decode[engine.Result](t, h.do(http.MethodGet, "/v1/report", "")); got.Samples != 7 {
		t.Errorf("cached report while busy = %+v", got)
	}
	<-h.srv.reportSlot
	if r := h.do(http.MethodGet, "/v1/report?from="+monday.Format(time.RFC3339)+"&to="+hm(12, 0).Format(time.RFC3339), ""); r.status != http.StatusOK {
		t.Errorf("after the running evaluation: status %d: %s", r.status, r.body)
	}
}

func TestPutCalendar(t *testing.T) {
	h := newHarness(t)
	body := `{"from":"2030-01-07T00:00:00Z","to":"2030-01-14T00:00:00Z","events":[
		{"title":"Allenamento","start":"2030-01-08T18:10:00Z","end":"2030-01-08T19:20:00Z"},
		{"title":"Vacanza","start":"2030-01-10T00:00:00+01:00","end":"2030-01-12T00:00:00+01:00"}]}`
	r := h.do(http.MethodPut, "/v1/calendar", body)
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	if got := decode[struct {
		Events int `json:"events"`
	}](t, r); got.Events != 2 {
		t.Errorf("response %s, want 2 events", r.body)
	}
	events, err := h.store.Events(t.Context(), monday, monday.AddDate(0, 0, 7))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Title != "Allenamento" || !events[1].Start.Equal(time.Date(2030, 1, 9, 23, 0, 0, 0, time.UTC)) {
		t.Errorf("stored events %+v", events)
	}
	if h.changed.Load() != 1 {
		t.Errorf("changed called %d times, want 1", h.changed.Load())
	}

	// An empty list clears the period.
	if r := h.do(http.MethodPut, "/v1/calendar", `{"from":"2030-01-07T00:00:00Z","to":"2030-01-14T00:00:00Z","events":[]}`); r.status != http.StatusOK {
		t.Fatalf("clear: status %d: %s", r.status, r.body)
	}
	if events, _ := h.store.Events(t.Context(), monday, monday.AddDate(0, 0, 7)); len(events) != 0 {
		t.Errorf("events after clearing = %+v", events)
	}
}

func TestPutCalendarValidation(t *testing.T) {
	h := newHarness(t)
	period := `"from":"2030-01-07T00:00:00Z","to":"2030-01-14T00:00:00Z"`
	tests := []struct {
		name, body, fragment string
	}{
		{"not JSON", `{`, "JSON"},
		{"unknown field", `{` + period + `,"events":[],"extra":1}`, "extra"},
		{"trailing data", `{` + period + `,"events":[]} {}`, "JSON"},
		{"missing period", `{"events":[]}`, "from"},
		{"period reversed", `{"from":"2030-01-14T00:00:00Z","to":"2030-01-07T00:00:00Z","events":[]}`, "prima"},
		{"bad time", `{` + period + `,"events":[{"title":"x","start":"domani","end":"2030-01-08T19:20:00Z"}]}`, "JSON"},
		{"empty title", `{` + period + `,"events":[{"title":"  ","start":"2030-01-08T18:10:00Z","end":"2030-01-08T19:20:00Z"}]}`, "evento 0"},
		{"ends before start", `{` + period + `,"events":[{"title":"x","start":"2030-01-08T19:20:00Z","end":"2030-01-08T18:10:00Z"}]}`, "evento 0"},
		{"outside the period", `{` + period + `,"events":[{"title":"x","start":"2030-02-08T18:10:00Z","end":"2030-02-08T19:20:00Z"}]}`, "evento 0"},
		// The store keeps whole seconds: these are valid as time.Time but empty or disjoint there.
		{"sub-second event", `{` + period + `,"events":[{"title":"x","start":"2030-01-08T18:10:00.2Z","end":"2030-01-08T18:10:00.7Z"}]}`, "evento 0"},
		{"event ends within the first second", `{` + period + `,"events":[{"title":"x","start":"2030-01-06T23:00:00Z","end":"2030-01-07T00:00:00.5Z"}]}`, "evento 0"},
		{"sub-second period", `{"from":"2030-01-07T00:00:00.2Z","to":"2030-01-07T00:00:00.7Z","events":[]}`, "prima"},
		{"period over 31 days", `{"from":"2030-01-01T00:00:00Z","to":"2030-02-10T00:00:00Z","events":[]}`, "giorni"},
		{"too many events", `{` + period + `,"events":[` + strings.TrimSuffix(strings.Repeat(`{"title":"x","start":"2030-01-08T10:00:00Z","end":"2030-01-08T11:00:00Z"},`, 5001), ",") + `]}`, "troppi eventi"},
		{"title too long", `{` + period + `,"events":[{"title":"` + strings.Repeat("à", 501) + `","start":"2030-01-08T10:00:00Z","end":"2030-01-08T11:00:00Z"}]}`, "titolo oltre 500"},
		{"missing start", `{` + period + `,"events":[{"title":"x","end":"2030-01-08T11:00:00Z"}]}`, "inizio e fine"},
		{"body too large", `{` + period + `,"events":[{"title":"` + strings.Repeat("x", maxBodyBytes) + `"}]}`, "grande"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			wantError(t, h.do(http.MethodPut, "/v1/calendar", tc.body), http.StatusBadRequest, tc.fragment)
		})
	}
	if h.changed.Load() != 0 {
		t.Errorf("changed called after invalid requests")
	}
	// The limits are inclusive.
	if r := h.do(http.MethodPut, "/v1/calendar", `{`+period+`,"events":[{"title":"`+strings.Repeat("à", 500)+`","start":"2030-01-08T10:00:00Z","end":"2030-01-08T11:00:00Z"}]}`); r.status != http.StatusOK {
		t.Errorf("500-character title: status %d: %s", r.status, r.body)
	}
}

func TestAtHome(t *testing.T) {
	h := newHarness(t)
	r := h.do(http.MethodPut, "/v1/settings/at-home", `{"on":true}`)
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	ivs, err := h.store.AtHomeIntervals(t.Context(), hm(11, 0), hm(13, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(ivs) != 1 || !ivs[0].Start.Equal(h.now) {
		t.Errorf("at-home intervals %+v, want on from now", ivs)
	}
	if h.changed.Load() != 1 {
		t.Errorf("changed called %d times, want 1", h.changed.Load())
	}
	wantError(t, h.do(http.MethodPut, "/v1/settings/at-home", `{}`), http.StatusBadRequest, "on")
	wantError(t, h.do(http.MethodPut, "/v1/settings/at-home", `{"on":"yes"}`), http.StatusBadRequest, "JSON")
}

func TestHeatNow(t *testing.T) {
	h := newHarness(t)
	r := h.do(http.MethodPost, "/v1/heat-now", "")
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got := decode[struct {
		Start  time.Time `json:"start"`
		End    time.Time `json:"end"`
		Source string    `json:"source"`
	}](t, r)
	if !got.Start.Equal(h.now) || !got.End.Equal(h.now.Add(2*time.Hour)) || got.Source != "app" {
		t.Errorf("response %+v, want two hours from now by the app", got)
	}
	ovs, err := h.store.Overrides(t.Context(), h.now, h.now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(ovs) != 1 || ovs[0].Source != "app" || !ovs[0].End.Equal(h.now.Add(2*time.Hour)) {
		t.Errorf("overrides %+v", ovs)
	}
	if h.changed.Load() != 1 {
		t.Errorf("changed called %d times, want 1", h.changed.Load())
	}
}

func TestRouting(t *testing.T) {
	h := newHarness(t)
	r := h.do(http.MethodGet, "/v1/heat-now", "")
	wantError(t, r, http.StatusMethodNotAllowed, "metodo")
	if allow := r.header.Get("Allow"); allow != http.MethodPost {
		t.Errorf("Allow = %q, want POST", allow)
	}
	wantError(t, h.do(http.MethodDelete, "/v1/status", ""), http.StatusMethodNotAllowed, "metodo")
	wantError(t, h.do(http.MethodGet, "/v1/nothing", ""), http.StatusNotFound, "trovato")
	wantError(t, h.do(http.MethodGet, "/", ""), http.StatusNotFound, "trovato")
}

func TestGuard(t *testing.T) {
	h := newHarness(t)
	for _, host := range []string{"localhost:8765", "[::1]:8765", "127.0.0.1", "LOCALHOST:8765"} {
		if r := h.do(http.MethodGet, "/v1/status", "", func(r *http.Request) { r.Host = host }); r.status != http.StatusOK {
			t.Errorf("Host %q: status %d, want 200", host, r.status)
		}
	}
	for _, host := range []string{"evil.example:8765", "10.0.0.10:8765", "127.0.0.1.evil.example", ""} {
		wantError(t, h.do(http.MethodGet, "/v1/status", "", func(r *http.Request) { r.Host = host }), http.StatusForbidden, "host")
	}
	r := h.do(http.MethodPost, "/v1/heat-now", "", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") })
	wantError(t, r, http.StatusForbidden, "browser")
	// Review m3: a no-cors request from a page carries Sec-Fetch-Site but may lack Origin.
	for _, site := range []string{"cross-site", "same-site"} {
		r := h.do(http.MethodGet, "/v1/report?from="+monday.Format(time.RFC3339), "", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", site) })
		wantError(t, r, http.StatusForbidden, "browser")
	}
	for _, site := range []string{"none", "same-origin"} {
		if r := h.do(http.MethodGet, "/v1/status", "", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", site) }); r.status != http.StatusOK {
			t.Errorf("Sec-Fetch-Site %s: status %d, want 200", site, r.status)
		}
	}
	if h.changed.Load() != 0 {
		t.Errorf("a refused request changed the state")
	}
}

func TestStoreErrorIsInternal(t *testing.T) {
	h := newHarness(t)
	_ = h.store.Close()
	r := h.do(http.MethodGet, "/v1/status", "")
	wantError(t, r, http.StatusInternalServerError, "errore interno")
	if strings.Contains(string(r.body), "sql") {
		t.Errorf("internal details leaked: %s", r.body)
	}
	if !strings.Contains(h.logs.String(), "database is closed") {
		t.Errorf("logs %q, want the cause", h.logs.String())
	}
}

func TestHTTPServerTimeouts(t *testing.T) {
	srv := newHarness(t).srv.HTTPServer()
	if srv.Handler == nil || srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 || srv.MaxHeaderBytes <= 0 {
		t.Errorf("server %+v, want a handler and every timeout set", srv)
	}
}

func TestDaily(t *testing.T) {
	h := newHarness(t)
	samples := h.fill()
	h.srv.o.Location = time.FixedZone("test", -8*3600)
	wantError(t, h.do(http.MethodGet, "/v1/daily?from=bad", ""), 400, "from")
	q := "?from=" + monday.Format(time.RFC3339) + "&to=" + h.now.Format(time.RFC3339)
	r := h.do(http.MethodGet, "/v1/daily"+q, "")
	if r.status != 200 {
		t.Fatalf("daily: %s", r.body)
	}
	got := decode[struct {
		Days []struct {
			Day        time.Time
			Real       float64 `json:"real_kwh"`
			Cost       float64 `json:"real_eur"`
			Shadow     float64 `json:"shadow_kwh"`
			ShadowCost float64 `json:"shadow_eur"`
			Base       float64 `json:"baseline_kwh"`
			Saved      float64 `json:"saved_kwh"`
			SavedCost  float64 `json:"saved_eur"`
		}
	}](t, r)
	if len(got.Days) != 2 || !got.Days[1].Day.Equal(hm(8, 0)) {
		t.Fatalf("days: %+v", got.Days)
	}
	var real, shadow, base, saved float64
	for _, d := range got.Days {
		real += d.Real
		shadow += d.Shadow
		base += d.Base
		saved += d.Saved
		if math.Abs(d.Cost-d.Real*0.3)+math.Abs(d.SavedCost-d.Saved*0.3)+math.Abs(d.ShadowCost-d.Shadow*0.3) > 1e-9 {
			t.Errorf("cost: %+v", d)
		}
	}
	report := decode[engine.Result](t, h.do(http.MethodGet, "/v1/report"+q, ""))
	for _, s := range report.Shadows {
		if s.Primary && math.Abs(real-engine.EnergyWh(samples)/1000)+math.Abs(shadow-s.KWh)+math.Abs(base-report.Baseline.KWh)+math.Abs(saved-s.SavedKWh) > 1e-8 {
			t.Errorf("daily totals disagree with meter or report: %+v, %+v", got.Days, s)
		}
	}
}

func TestDailyWithoutCutoff(t *testing.T) {
	h := newHarness(t)
	for _, at := range []time.Time{monday.Add(-30 * time.Second), monday.Add(time.Minute)} {
		if err := h.store.InsertSample(t.Context(), store.Sample{At: at, PowerW: 1200}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.do(http.MethodGet, "/v1/daily", "")
	got := decode[struct {
		Days []struct {
			Real  *float64 `json:"real_kwh"`
			Saved *float64 `json:"saved_kwh"`
		}
	}](t, r)
	if len(got.Days) != 2 || got.Days[0].Real == nil || *got.Days[0].Real != 0.01 || got.Days[1].Real == nil || *got.Days[1].Real != 0.02 || got.Days[1].Saved != nil {
		t.Fatalf("daily: %s", r.body)
	}
}

func TestSeriesDemand(t *testing.T) {
	h := newHarness(t)
	h.fill()
	res, err := engine.Evaluate(t.Context(), h.srv.deps(), monday, h.now, h.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.cache.Set(res)
	r := h.do(http.MethodGet, "/v1/series", "")
	got := decode[struct {
		Points []struct {
			Tank     *float64 `json:"shadow_tank_c"`
			Need     *int     `json:"need"`
			Reason   *string  `json:"need_reason"`
			Required *float64 `json:"required_c"`
		}
	}](t, r)
	var seen bool
	for _, p := range got.Points {
		if p.Tank == nil {
			if p.Need != nil || p.Required != nil || p.Reason != nil {
				t.Fatal("demand outside simulation")
			}
			continue
		}
		if p.Need == nil || p.Reason == nil || *p.Reason == "" || p.Required == nil {
			t.Fatal("missing demand")
		}
		seen = seen || *p.Need == 0
	}
	if !seen {
		t.Fatal("no low-need points")
	}
}

func TestStatusNeverSubstitutesReplay(t *testing.T) {
	h := newHarness(t)
	h.cache.Set(engine.Result{EnoughData: true, Decision: &engine.Decision{TankC: f64(74)}})
	status := func() *EvaluationStatus { return decode[Status](t, h.do(http.MethodGet, "/v1/status", "")).Evaluation }
	if ev := status(); ev != nil && ev.Decision != nil {
		t.Fatal("replay leaked into status before current estimate")
	}
	h.cache.SetCurrent(&engine.Decision{TankC: f64(57), Uncertain: true, Uncertainty: "off"})
	ev := status()
	if ev == nil || ev.Decision == nil || !ev.Decision.Uncertain || ev.Decision.Uncertainty != "off" || *ev.Decision.TankC != 57 {
		t.Fatal("missing current uncertainty")
	}
	replay := decode[engine.Result](t, h.do(http.MethodGet, "/v1/report", ""))
	if *replay.Decision.TankC != 74 {
		t.Fatal("current estimate changed the historical report")
	}
}

func TestBearerRequiredBeforeDispatch(t *testing.T) {
	h := newHarness(t)
	for _, route := range []struct{ method, path string }{
		{"POST", "trial/stop"}, {"GET", "status"}, {"GET", "cycles"}, {"GET", "series"}, {"GET", "daily"}, {"GET", "report"},
		{"PUT", "calendar"}, {"PUT", "settings/at-home"}, {"POST", "heat-now"}, {"PUT", "extra-showers"}, {"POST", "extra-showers/preview"},
		{"PUT", "completed-showers"}, {"GET", "forecast"}, {"GET", "showers"}, {"PUT", "shower-changes"}, {"POST", "shower-changes/preview"},
	} {
		for _, headers := range [][]string{
			nil, {"Bearer "}, {"Bearer " + strings.Repeat("b", 64)}, {"Basic " + testToken},
			{"Bearer " + testToken, "Bearer " + testToken},
		} {
			r := h.do(route.method, "/v1/"+route.path+"?token="+testToken, "", func(req *http.Request) {
				req.Header.Del("Authorization")
				for _, v := range headers {
					req.Header.Add("Authorization", v)
				}
			})
			if r.status != http.StatusUnauthorized || r.header.Get("WWW-Authenticate") != "Bearer" ||
				bytes.Contains(r.body, []byte(testToken)) {
				t.Fatalf("expected generic authentication challenge for %s, got %d", route.path, r.status)
			}
		}
	}
	if h.changed.Load() != 0 || strings.Contains(h.logs.String(), testToken) {
		t.Fatal("unauthorized request caused a write or disclosed credentials")
	}
	h.srv.o.Token = ""
	if h.do("GET", "/v1/status", "").status != http.StatusUnauthorized {
		t.Fatal("server without credentials must fail closed")
	}
}

func TestExtraShowersAPI(t *testing.T) {
	h := newHarness(t)
	temp, inlet := 70.0, 15.0
	h.cache.SetCurrent(&engine.Decision{At: h.now, TankC: &temp, InletC: &inlet})
	const path = "/v1/extra-showers"
	const one = `{"count":1}`
	for _, body := range []string{`{}`, `{"count":3}`, `{"count":-1}`, `{"count":0,"at":"invalid"}`, `{"count":1,"ignore":0}`,
		`{"count":1,"at":"` + h.now.Add(-time.Minute).Format(time.RFC3339) + `"}`,
		`{"count":2,"at":"` + h.now.Add(25*time.Hour).Format(time.RFC3339) + `"}`} {
		if r := h.do("PUT", path, body); r.status != 400 {
			t.Fatalf("expected 400, got %d", r.status)
		}
	}
	status := func() *schedule.Extra { return decode[Status](t, h.do("GET", "/v1/status", "")).Extra }
	p := decode[engine.ExtraPlan](t, h.do("POST", path+"/preview", one))
	if p.Target != 1 || p.Count != 1 || p.ReadyAt == nil || !p.ReadyAt.Equal(h.now) || status() != nil || h.changed.Load() != 0 {
		t.Fatalf("low-need preview: %+v", p)
	}
	at := h.now.Add(5 * time.Hour)
	body := `{"count":1,"at":"` + at.Format(time.RFC3339) + `"}`
	p = decode[engine.ExtraPlan](t, h.do("PUT", path, body))
	if p.Target != 3 || !p.Start.Equal(at) || !p.End.Equal(at.Add(2*time.Hour)) || status() == nil || h.changed.Load() != 1 {
		t.Fatalf("scheduled: %+v", p)
	}
	if r := h.do("PUT", path, strings.Replace(body, "count\":1", "count\":2", 1)); r.status != 422 || status().Count != 1 {
		t.Fatal("impossible replacement must leave reservation intact")
	}
	h.cache.SetCurrent(nil)
	if r := h.do("PUT", path, `{"count":0}`); r.status != 200 || status() != nil || h.changed.Load() != 2 {
		t.Fatal("cancel without current estimate")
	}
	h.cache.SetCurrent(&engine.Decision{At: h.now, TankC: &temp, InletC: &inlet})
	if r := h.do("PUT", path, one); r.status != 200 {
		t.Fatal("immediate request")
	}
	h.now = h.now.Add(2 * time.Hour)
	if status() != nil {
		t.Fatal("expired reservation")
	}
}

func TestAtHomeThrough(t *testing.T) {
	h := newHarness(t)
	const path = "/v1/settings/at-home"
	type setting struct {
		On      bool   `json:"on"`
		Through string `json:"through"`
	}
	status := func() setting {
		t.Helper()
		s := decode[struct {
			Home *setting `json:"at_home"`
		}](t, h.do("GET", "/v1/status", ""))
		if s.Home == nil {
			t.Fatal("missing at_home")
		}
		return *s.Home
	}
	put := func(body string, want setting) {
		t.Helper()
		r := h.do("PUT", path, body)
		if r.status != 200 || decode[setting](t, r) != want || status() != want {
			t.Fatalf("unconfirmed change %s", r.body)
		}
	}
	if status() != (setting{}) {
		t.Fatal("expected off by default")
	}
	put(`{"on":true,"through":"2030-01-07"}`, setting{true, "2030-01-07"})
	for _, body := range []string{`{"on":false,"through":"2030-01-08"}`, `{"on":true,"through":"2030-01-06"}`, `{"on":true,"through":"2030-02-29"}`, `{"on":true,"through":""}`, `{"on":true,"through":"2030-01-08T00:00:00Z"}`} {
		wantError(t, h.do("PUT", path, body), 400, "through")
	}
	if h.changed.Load() != 1 || status().Through != "2030-01-07" {
		t.Fatal("invalid date changed the active setting")
	}
	h.cache.SetCurrent(&engine.Decision{At: h.now, TankC: f64(65), InletC: f64(15)})
	f := decode[engine.Forecast](t, h.do("GET", "/v1/forecast", ""))
	if f.Current == nil || len(f.Current.Points) < 2 {
		t.Fatal("missing forecast")
	}
	ps := f.Current.Points
	if ps[0].Need != 2 || ps[len(ps)-1].Need != 0 {
		t.Fatal("forecast did not return to normal tomorrow")
	}
	h.now = hm(24, 0).Add(-time.Second)
	if !status().On {
		t.Fatal("last day must be included")
	}
	h.now = hm(24, 0)
	if status() != (setting{}) {
		t.Fatal("setting still active at midnight")
	}
	put(`{"on":true}`, setting{On: true})
	put(`{"on":false}`, setting{})
}

func TestAtHomeLocalMidnight(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		t.Fatal(err)
	}
	for _, month := range []time.Month{time.March, time.October} {
		h := newHarness(t)
		h.srv.o.Location = loc
		day := time.Date(2030, month+1, 0, 0, 0, 0, 0, loc)
		for day.Weekday() != time.Sunday {
			day = day.AddDate(0, 0, -1)
		}
		h.now = day.UTC()
		r := h.do("PUT", "/v1/settings/at-home", `{"on":true,"through":"`+day.Format(time.DateOnly)+`"}`)
		if r.status != 200 {
			t.Fatal(string(r.body))
		}
		ivs, err := h.store.AtHomeIntervals(t.Context(), h.now, h.now.Add(48*time.Hour))
		if err != nil || len(ivs) != 1 || !ivs[0].End.Equal(day.AddDate(0, 0, 1)) {
			t.Fatalf("wrong local end: %v, %v", ivs, err)
		}
	}
}

func TestCompletedShowers(t *testing.T) {
	h := newHarness(t)
	const path = "/v1/completed-showers"
	const valid = `{"meter_cutoff":"2030-01-07T10:00:00Z","previous_liters":0,"liters":40}`
	for _, bad := range []string{"{}", strings.Replace(valid, "40", "41", 1), strings.Replace(valid, `"previous_liters":0,`, "", 1), strings.Replace(valid, "00Z", "00.1Z", 1)} {
		if r := h.do("PUT", path, bad); r.status != 400 {
			t.Fatalf("invalid %s returned %d", bad, r.status)
		}
	}
	if r := h.do("PUT", path, valid); r.status != 422 {
		t.Fatalf("no estimate: %d", r.status)
	}
	cutoff := hm(10, 0)
	state := store.Estimate{At: h.now, MeterCutoff: cutoff, LastCutoff: cutoff, TankC: 68}
	if err := h.store.InsertDecision(t.Context(), store.Decision{At: h.now, Estimate: &state, TankC: &state.TankC}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.InsertSample(t.Context(), store.Sample{At: h.now, On: true, PowerW: 1200}); err != nil {
		t.Fatal(err)
	}
	d := engine.Decision{At: h.now, MeterCutoff: cutoff, TankC: &state.TankC, Uncertain: true, Uncertainty: "heating"}
	h.cache.SetCurrent(&d)
	r := h.do("PUT", path, valid)
	if r.status != 200 || decode[map[string]int](t, r)["reported_liters"] != 40 {
		t.Fatalf("report: %s", r.body)
	}
	if h.do("PUT", path, valid).status != 409 {
		t.Fatal("retried shower was not rejected")
	}
	next := d
	next.ReportedLiters = 40
	h.cache.SetCurrent(&next)
	body := `{"meter_cutoff":"2030-01-07T10:00:00Z","previous_liters":40,"liters":85}`
	if h.do("PUT", path, strings.Replace(body, "10:00", "09:00", 1)).status != 409 {
		t.Fatal("wrong cutoff")
	}
	if h.do("PUT", path, body).status != 200 {
		t.Fatal("second shower rejected")
	}
	latest := next
	latest.ReportedLiters = 125
	h.cache.SetCurrent(&latest)
	h.now = h.now.Add(2 * time.Minute)
	if h.do("PUT", path, strings.Replace(body, ":40", ":125", 1)).status != 422 {
		t.Fatal("meter stopped")
	}
	if h.changed.Load() != 2 {
		t.Fatal("unexpected refreshes")
	}
}

func TestTrialStatusAndStop(t *testing.T) {
	h := newHarness(t)
	if r := h.do("POST", "/v1/trial/stop", ""); r.status != 409 {
		t.Fatalf("no trial %d", r.status)
	}
	x := store.Trial{Phase: store.Active, Started: h.now}
	h.srv.o.Trial = func() store.Trial { return x }
	h.srv.o.StopTrial = func(context.Context) error { x.Phase = store.Returning; return nil }
	r := h.do("GET", "/v1/status", "")
	status := decode[Status](t, r)
	if status.Mode != "live" || status.Trial == nil || !status.Trial.End.Equal(x.End()) {
		t.Fatal(string(r.body))
	}
	if r := h.do("POST", "/v1/trial/stop", ""); r.status != 200 || h.changed.Load() != 1 || x.Phase != store.Returning {
		t.Fatal(r.status)
	}
}
