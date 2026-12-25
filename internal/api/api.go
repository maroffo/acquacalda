// ABOUTME: Local HTTP JSON API of the service: status, cycles, series, report, calendar, at-home switch, heat now
// ABOUTME: Loopback only: refuses non-loopback Host headers and browser requests, caps bodies, answers errors in JSON

// Package api serves the dry-run state to the Mac app and to curl. Handlers depend on small
// interfaces (the store, termometri, the cached evaluation) so they can be tested with httptest.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/termometri"
)

const (
	maxBodyBytes    = 1 << 20
	maxEvents       = 5000
	maxTitleRunes   = 500
	maxSpan         = 31 * 24 * time.Hour
	maxSeriesPoints = 20000
	defaultSpan     = 24 * time.Hour
	reportSpan      = 7 * 24 * time.Hour
	defaultStep     = 5 * time.Minute
	minStep         = time.Minute
	outdoorMaxAge   = 2 * time.Hour // as termometri.Reader.OutdoorAt
	overrideSource  = "app"
)

// Store is the part of the service store the API uses.
type Store interface {
	engine.Store
	ReportShower(ctx context.Context, cutoff time.Time, before, liters int) (bool, error)
	AddChange(context.Context, schedule.Change) (int64, error)
	RestoreChange(context.Context, int64, time.Time) (bool, error)
	SetExtra(context.Context, schedule.Extra) error
	LatestEstimate(context.Context) (store.Estimate, error)
	LatestSample(ctx context.Context) (store.Sample, bool, error)
	ReplaceEvents(ctx context.Context, from, to time.Time, events []store.Event) error
	SetAtHome(ctx context.Context, at time.Time, on bool, end time.Time) error
	AtHome(ctx context.Context, at time.Time) (bool, time.Time, error)
	AddOverride(ctx context.Context, start, end time.Time, source string) error
}

// Weather is the termometri database: outdoor temperature and hourly weather.
type Weather interface {
	engine.Outdoor
	WeatherHours(ctx context.Context, from, to time.Time) ([]termometri.WeatherHour, error)
}

// Options configure a Server.
type Options struct {
	Trial     func() store.Trial
	StopTrial func(context.Context) error
	Token     string // shared bearer credential, required for every route
	Config    config.Config
	Store     Store
	Weather   Weather          // nil: no outdoor temperature or weather; the inlet is the configured fallback
	Cache     *engine.Cache    // the latest evaluation, kept by the evaluator loop
	Now       func() time.Time // nil: time.Now
	Location  *time.Location   // wall clock of the schedule and of "today"; nil: time.Local
	Changed   func()           // called after a write that changes the decision; may be nil
	Log       *slog.Logger     // nil: slog.Default()
}

// Server is the HTTP API.
type Server struct {
	edits      sync.Mutex // keep the schedule stable through validation and confirmation
	o          Options
	mux        *http.ServeMux
	reportSlot chan struct{} // holds a token while an on-demand report is evaluated
}

// New returns a Server with the given options.
func New(o Options) *Server {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Location == nil {
		o.Location = time.Local
	}
	if o.Changed == nil {
		o.Changed = func() {}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Cache == nil {
		o.Cache = &engine.Cache{}
	}
	s := &Server{o: o, mux: http.NewServeMux(), reportSlot: make(chan struct{}, 1)}
	s.route("/v1/trial/stop", http.MethodPost, s.stopTrial)
	s.route("/v1/status", http.MethodGet, s.status)
	s.route("/v1/forecast", http.MethodGet, s.forecast)
	s.route("/v1/cycles", http.MethodGet, s.cycles)
	s.route("/v1/series", http.MethodGet, s.series)
	s.route("/v1/daily", http.MethodGet, s.daily)
	s.route("/v1/report", http.MethodGet, s.report)
	s.route("/v1/calendar", http.MethodPut, s.putCalendar)
	s.route("/v1/settings/at-home", http.MethodPut, s.putAtHome)
	s.route("/v1/completed-showers", http.MethodPut, s.completedShower)
	s.route("/v1/showers", http.MethodGet, s.showers)
	s.route("/v1/shower-changes", http.MethodPut, s.changeShower)
	s.route("/v1/shower-changes/preview", http.MethodPost, s.changeShower)
	s.route("/v1/extra-showers", http.MethodPut, s.extraShowers)
	s.route("/v1/extra-showers/preview", http.MethodPost, s.extraShowers)
	s.route("/v1/heat-now", http.MethodPost, s.heatNow)
	s.mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "percorso non trovato")
	})
	return s
}

// Handler checks the loopback and browser guards before authentication and dispatch.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			writeError(w, http.StatusForbidden, "host non ammesso: usa 127.0.0.1, ::1 o localhost")
			return
		}
		if r.Header.Get("Origin") != "" || !sameSiteOrUser(r.Header.Get("Sec-Fetch-Site")) {
			writeError(w, http.StatusForbidden, "richieste dal browser non ammesse")
			return
		}
		headers := r.Header.Values("Authorization")
		if len(headers) != 1 || !validToken(s.o.Token) ||
			subtle.ConstantTimeCompare([]byte(headers[0]), []byte("Bearer "+s.o.Token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "autenticazione API richiesta")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		s.mux.ServeHTTP(w, r)
	})
}

// HTTPServer returns an http.Server for the API with read, write and idle timeouts.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      2 * time.Minute, // a report over a month runs a few shadow tanks
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(s.o.Log.Handler(), slog.LevelWarn),
	}
}

// loopbackHost accepts "localhost" and loopback addresses, with or without a port. It blocks
// DNS rebinding: a page on another name that resolves to 127.0.0.1 still sends its own Host.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && ip.IsLoopback()
}

// sameSiteOrUser accepts a request without Sec-Fetch-Site (curl, the Mac app) or one the user
// started directly ("none") or from this origin; a page on another site sends "cross-site" or
// "same-site" even for no-cors requests without an Origin header.
func sameSiteOrUser(site string) bool {
	return site == "" || site == "none" || site == "same-origin"
}

func (s *Server) route(path, method string, h func(http.ResponseWriter, *http.Request)) {
	s.mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeError(w, http.StatusMethodNotAllowed, "metodo non ammesso: usa "+method)
			return
		}
		h(w, r)
	})
}

func (s *Server) deps() engine.Deps {
	d := engine.Deps{Config: s.o.Config, Store: s.o.Store, Location: s.o.Location}
	if s.o.Weather != nil {
		d.Outdoor = s.o.Weather
	}
	return d
}

func (s *Server) internal(w http.ResponseWriter, r *http.Request, err error) {
	s.o.Log.Error("api", "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "errore interno")
}

// HomeSetting uses an inclusive local date. An omitted date leaves the switch untimed.
type HomeSetting struct {
	On      bool   `json:"on"`
	Through string `json:"through,omitempty"`
}

// Status is the body of GET /v1/status.
type Status struct {
	Trial      *TrialStatus      `json:"trial,omitempty"`
	AtHome     HomeSetting       `json:"at_home"`
	Extra      *schedule.Extra   `json:"extra,omitempty"`
	Mode       string            `json:"mode"`
	Now        time.Time         `json:"now"`
	Plug       *PlugStatus       `json:"plug"`
	Evaluation *EvaluationStatus `json:"evaluation"`
	Today      engine.Energy     `json:"today"` // metered since local midnight
}

// PlugStatus is the latest plug sample.
type PlugStatus struct {
	At     time.Time `json:"at"`
	On     bool      `json:"on"`
	PowerW float64   `json:"power_w"`
}

// EvaluationStatus summarizes the cached evaluation.
type EvaluationStatus struct {
	EnoughData bool             `json:"enough_data"`
	Stale      bool             `json:"stale"` // the decision comes from samples that stopped long ago
	Message    string           `json:"message,omitempty"`
	Warnings   []string         `json:"warnings,omitempty"`
	Start      time.Time        `json:"start,omitzero"` // shadow period
	End        time.Time        `json:"end,omitzero"`
	Decision   *engine.Decision `json:"decision"`
}

type TrialStatus struct {
	Phase   string    `json:"phase"`
	Note    string    `json:"note,omitempty"`
	Started time.Time `json:"started,omitzero"`
	End     time.Time `json:"end,omitzero"`
}

func (s *Server) stopTrial(w http.ResponseWriter, r *http.Request) {
	if s.o.StopTrial == nil {
		writeError(w, http.StatusConflict, "nessuna prova in corso")
		return
	}
	if err := s.o.StopTrial(r.Context()); err != nil {
		s.internal(w, r, err)
		return
	}
	s.o.Changed()
	writeJSON(w, http.StatusOK, map[string]bool{"stopping": true})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.o.Now()
	out := Status{Mode: string(s.o.Config.Mode), Now: now}
	if s.o.Trial != nil {
		x := s.o.Trial()
		out.Trial = &TrialStatus{Phase: x.Phase, Started: x.Started, End: x.End(), Note: x.Note}
		if x.Phase == store.Active || x.Phase == store.Returning {
			out.Mode = string(config.ModeLive)
		}
	}

	on, end, err := s.o.Store.AtHome(ctx, now)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	out.AtHome.On = on
	if !end.IsZero() {
		out.AtHome.Through = end.In(s.o.Location).AddDate(0, 0, -1).Format(time.DateOnly)
	}
	latest, ok, err := s.o.Store.LatestSample(ctx)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if ok {
		out.Plug = &PlugStatus{At: latest.At, On: latest.On, PowerW: latest.PowerW}
	}
	extras, err := s.o.Store.Extras(ctx, now, now.Add(time.Second))
	if err != nil {
		s.internal(w, r, err)
		return
	}
	for _, x := range extras {
		if x.Known(now) {
			out.Extra = &x
		}
	}
	dec := s.o.Cache.Current()
	if res, ok := s.o.Cache.Get(); ok || dec != nil {
		out.Evaluation = &EvaluationStatus{
			EnoughData: dec != nil, Warnings: res.Warnings,
			Stale: dec != nil && dec.Stale,
			Start: res.Start, End: res.End, Decision: dec,
		}
		if dec == nil {
			out.Evaluation.Message = res.Message
			if res.Message == "" {
				out.Evaluation.Message = "Stima corrente non disponibile"
			}
		}
	}
	y, m, d := now.In(s.o.Location).Date()
	today, err := s.o.Store.Samples(ctx, time.Date(y, m, d, 0, 0, 0, 0, s.o.Location), now)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	kwh := engine.EnergyWh(today) / 1000
	out.Today = engine.Energy{KWh: kwh, EUR: kwh * s.o.Config.TariffEURPerKWh}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) cycles(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.period(r.URL.Query(), defaultSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cs, err := engine.Cycles(r.Context(), s.deps(), from, to)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		From   time.Time      `json:"from"`
		To     time.Time      `json:"to"`
		Cycles []engine.Cycle `json:"cycles"`
	}{from, to, cs})
}

// Series is the body of GET /v1/series.
type Series struct {
	From        time.Time     `json:"from"`
	To          time.Time     `json:"to"`
	StepSeconds int64         `json:"step_seconds"`
	Points      []SeriesPoint `json:"points"`
	Warnings    []string      `json:"warnings,omitempty"`
}

// SeriesPoint is one step of the series; a value is nil when its source has nothing there.
type SeriesPoint struct {
	At            time.Time `json:"at"`
	PowerW        *float64  `json:"power_w"`       // mean of the samples in the step
	OutdoorC      *float64  `json:"outdoor_c"`     // latest outdoor reading, at most 2 hours old
	CloudCover    *float64  `json:"cloud_cover"`   // weather hour containing At
	Precipitation *float64  `json:"precipitation"` // weather hour containing At
	ShadowTankC   *float64  `json:"shadow_tank_c"` // cached evaluation's primary shadow
	ShadowOn      *bool     `json:"shadow_on"`
	RequiredC     *float64  `json:"required_c"`
	Need          *int      `json:"need"`
	NeedReason    *string   `json:"need_reason"`
}

func (s *Server) series(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, to, err := s.period(q, defaultSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	step := defaultStep
	if v := q.Get("step"); v != "" {
		if step, err = time.ParseDuration(v); err != nil {
			writeError(w, http.StatusBadRequest, "step non valido: usa una durata come 5m o 1h")
			return
		}
	}
	if step < minStep {
		writeError(w, http.StatusBadRequest, "step deve essere almeno 1m")
		return
	}
	if n := to.Sub(from) / step; n > maxSeriesPoints {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("troppi punti (%d): al massimo %d, aumenta step", n, maxSeriesPoints))
		return
	}

	ctx := r.Context()
	samples, err := s.o.Store.Samples(ctx, from, to)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	out := Series{From: from, To: to, StepSeconds: int64(step / time.Second), Points: []SeriesPoint{}}
	var outdoor []termometri.Point
	var hours []termometri.WeatherHour
	if s.o.Weather != nil {
		if outdoor, err = s.o.Weather.OutdoorSeries(ctx, s.o.Config.Termometri.OutdoorSensorID, from.Add(-outdoorMaxAge), to); err != nil {
			out.Warnings = append(out.Warnings, "temperatura esterna non disponibile: "+err.Error())
		}
		if hours, err = s.o.Weather.WeatherHours(ctx, from.Add(-time.Hour), to); err != nil {
			out.Warnings = append(out.Warnings, "meteo non disponibile: "+err.Error())
		}
	}
	cached, haveShadow := s.o.Cache.Get()
	haveShadow = haveShadow && cached.EnoughData

	next := 0
	for t := from; t.Before(to); t = t.Add(step) {
		p := SeriesPoint{At: t}
		var sum float64
		n := 0
		for ; next < len(samples) && samples[next].At.Before(t.Add(step)); next++ {
			sum += samples[next].PowerW
			n++
		}
		if n > 0 {
			p.PowerW = ptr(sum / float64(n))
		}
		if i := latestAtOrBefore(len(outdoor), func(i int) time.Time { return outdoor[i].At }, t); i >= 0 && t.Sub(outdoor[i].At) <= outdoorMaxAge {
			p.OutdoorC = ptr(outdoor[i].Celsius)
		}
		if i := latestAtOrBefore(len(hours), func(i int) time.Time { return hours[i].Hour }, t); i >= 0 && t.Sub(hours[i].Hour) < time.Hour {
			p.CloudCover, p.Precipitation = hours[i].CloudCover, hours[i].Precipitation
		}
		if haveShadow && t.Before(cached.End) {
			tl := cached.Timeline
			if i := latestAtOrBefore(len(tl), func(i int) time.Time { return tl[i].At }, t); i >= 0 {
				p.ShadowTankC, p.ShadowOn = ptr(tl[i].TankC), ptr(tl[i].On)
				p.RequiredC, p.Need, p.NeedReason = tl[i].RequiredC, ptr(tl[i].Need), ptr(tl[i].NeedReason)
			}
		}
		out.Points = append(out.Points, p)
	}
	writeJSON(w, http.StatusOK, out)
}

// latestAtOrBefore is the index of the last of n time-sorted items at or before t, or -1.
func latestAtOrBefore(n int, at func(int) time.Time, t time.Time) int {
	return sort.Search(n, func(i int) bool { return at(i).After(t) }) - 1
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !q.Has("from") && !q.Has("to") {
		res, ok := s.o.Cache.Get()
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "valutazione non ancora disponibile: riprova tra poco")
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	from, to, err := s.period(q, reportSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	select {
	case s.reportSlot <- struct{}{}:
		defer func() { <-s.reportSlot }()
	default:
		writeError(w, http.StatusServiceUnavailable, "un altro rapporto è in corso: riprova tra poco")
		return
	}
	now := s.o.Now()
	if to.Before(now) {
		now = to
	}
	res, err := engine.Evaluate(r.Context(), s.deps(), from, to, now, nil)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// timeHint explains the time format of the query: a literal + in a query string reads as a space.
const timeHint = "usa RFC 3339, per esempio 2026-12-19T07:00:00Z; il + di un fuso orario va scritto %2B nella query"

// period reads from and to (RFC 3339). A missing to is now; a missing from is span before to.
func (s *Server) period(q url.Values, span time.Duration) (from, to time.Time, err error) {
	to = s.o.Now()
	if v := q.Get("to"); v != "" {
		if to, err = time.Parse(time.RFC3339, v); err != nil {
			return from, to, fmt.Errorf("to non valido: %s", timeHint)
		}
	}
	from = to.Add(-span)
	if v := q.Get("from"); v != "" {
		if from, err = time.Parse(time.RFC3339, v); err != nil {
			return from, to, fmt.Errorf("from non valido: %s", timeHint)
		}
	}
	return from, to, checkPeriod(from, to)
}

func checkPeriod(from, to time.Time) error {
	if from.IsZero() || to.IsZero() {
		return errors.New("from e to sono obbligatori")
	}
	if !from.Before(to) {
		return errors.New("from deve essere prima di to")
	}
	if to.Sub(from) > maxSpan {
		return fmt.Errorf("periodo troppo lungo: al massimo %d giorni", int(maxSpan.Hours()/24))
	}
	return nil
}

// CalendarEvent is a calendar event as the app and the import file send it (RFC 3339 times).
type CalendarEvent struct {
	Title string    `json:"title"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// CalendarUpdate is the body of PUT /v1/calendar: the events of [From, To), which replace
// the stored events overlapping that period.
type CalendarUpdate struct {
	From   time.Time       `json:"from"`
	To     time.Time       `json:"to"`
	Events []CalendarEvent `json:"events"`
}

// StoreEvents validates the update and converts its events for the store. Every event needs
// a title, must end after it starts, and must overlap [From, To). Times are compared in whole
// seconds, as store.ReplaceEvents does, so the store never rejects an update that passed here
// and any error it returns is an internal one.
func (u CalendarUpdate) StoreEvents() ([]store.Event, error) {
	if u.From.IsZero() || u.To.IsZero() {
		return nil, errors.New("from e to sono obbligatori")
	}
	from, to := u.From.Unix(), u.To.Unix()
	if from >= to {
		return nil, errors.New("from deve essere prima di to di almeno un secondo")
	}
	if len(u.Events) > maxEvents {
		return nil, fmt.Errorf("troppi eventi (%d): al massimo %d", len(u.Events), maxEvents)
	}
	out := make([]store.Event, len(u.Events))
	for i, e := range u.Events {
		title := strings.TrimSpace(e.Title)
		start, end := e.Start.Unix(), e.End.Unix()
		switch {
		case title == "":
			return nil, fmt.Errorf("evento %d: titolo vuoto", i)
		case len([]rune(title)) > maxTitleRunes:
			return nil, fmt.Errorf("evento %d: titolo oltre %d caratteri", i, maxTitleRunes)
		case e.Start.IsZero() || e.End.IsZero():
			return nil, fmt.Errorf("evento %d: inizio e fine sono obbligatori", i)
		case end <= start:
			return nil, fmt.Errorf("evento %d: la fine deve venire almeno un secondo dopo l'inizio", i)
		case start >= to || end <= from:
			return nil, fmt.Errorf("evento %d: fuori dal periodo da from a to", i)
		}
		out[i] = store.Event{Title: title, Start: e.Start, End: e.End}
	}
	return out, nil
}

func (s *Server) putCalendar(w http.ResponseWriter, r *http.Request) {
	var u CalendarUpdate
	if err := DecodeJSON(r.Body, &u); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	events, err := u.StoreEvents()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if u.To.Sub(u.From) > maxSpan {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("periodo troppo lungo: al massimo %d giorni", int(maxSpan.Hours()/24)))
		return
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	if err := s.o.Store.ReplaceEvents(r.Context(), u.From, u.To, events); err != nil {
		s.internal(w, r, err)
		return
	}
	s.o.Changed()
	writeJSON(w, http.StatusOK, struct {
		From   time.Time `json:"from"`
		To     time.Time `json:"to"`
		Events int       `json:"events"`
	}{u.From, u.To, len(events)})
}

func (s *Server) putAtHome(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On      *bool   `json:"on"`
		Through *string `json:"through"`
	}
	if err := DecodeJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.On == nil {
		writeError(w, http.StatusBadRequest, `manca il campo "on" (true o false)`)
		return
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	now := s.o.Now()
	var end time.Time
	setting := HomeSetting{On: *body.On}
	if body.Through != nil {
		day, err := time.ParseInLocation(time.DateOnly, *body.Through, s.o.Location)
		if !setting.On || err != nil || !day.AddDate(0, 0, 1).After(now) {
			writeError(w, http.StatusBadRequest, "through richiede on=true e una data da oggi in poi nel formato AAAA-MM-GG")
			return
		}
		setting.Through = *body.Through
		end = day.AddDate(0, 0, 1)
	}
	if err := s.o.Store.SetAtHome(r.Context(), now, setting.On, end); err != nil {
		s.internal(w, r, err)
		return
	}
	s.o.Changed()
	writeJSON(w, http.StatusOK, setting)
}

func (s *Server) heatNow(w http.ResponseWriter, r *http.Request) {
	start := s.o.Now()
	end := start.Add(s.o.Config.Schedule.ManualOverride)
	if err := s.o.Store.AddOverride(r.Context(), start, end, overrideSource); err != nil {
		s.internal(w, r, err)
		return
	}
	s.o.Changed()
	writeJSON(w, http.StatusOK, struct {
		Start  time.Time `json:"start"`
		End    time.Time `json:"end"`
		Source string    `json:"source"`
	}{start, end, overrideSource})
}

// DecodeJSON decodes exactly one JSON value into v, refusing unknown fields and trailing data.
// Its errors are in Italian, for the user.
func DecodeJSON(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return fmt.Errorf("corpo della richiesta troppo grande: al massimo %d byte", maxBodyBytes)
		}
		return fmt.Errorf("JSON non valido: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("JSON non valido: dati dopo l'oggetto")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		body = []byte(`{"error":"errore interno"}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, struct {
		Error string `json:"error"`
	}{message})
}

func ptr[T any](v T) *T { return &v }

func (s *Server) daily(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.period(r.URL.Query(), defaultSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	select {
	case s.reportSlot <- struct{}{}:
		defer func() { <-s.reportSlot }()
	default:
		writeError(w, http.StatusServiceUnavailable, "un altro rapporto è in corso: riprova tra poco")
		return
	}
	result, err := engine.Daily(r.Context(), s.deps(), from, to)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		From        time.Time    `json:"from"`
		To          time.Time    `json:"to"`
		Days        []engine.Day `json:"days"`
		Approximate bool         `json:"approximate"`
	}{from, to, result.Days, result.Approximate})
}

// forecast only reads the running estimate and the confirmed program.
func (s *Server) forecast(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	state, err := s.o.Store.LatestEstimate(ctx)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	f, err := engine.Forecast24(ctx, s.deps(), s.o.Now().Truncate(time.Second), s.o.Cache.Current(), state, nil, nil)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

// A PUT replaces the outstanding request. POST previews without writing.
// Cancellation is always possible, even when the estimate is unavailable.
func (s *Server) extraShowers(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Count *int       `json:"count"`
		At    *time.Time `json:"at"`
	}
	if err := DecodeJSON(r.Body, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	preview := r.Method == http.MethodPost
	if !preview {
		s.edits.Lock()
		defer s.edits.Unlock()
	}
	if body.Count == nil || *body.Count < 0 || *body.Count > 2 || (*body.Count == 0 && (preview || body.At != nil)) {
		writeError(w, 400, "indica una o due docce extra, oppure zero per annullare")
		return
	}
	now := s.o.Now().Truncate(time.Second)
	start := now
	if body.At != nil {
		start = body.At.Truncate(time.Second)
		if start.Before(now) || start.After(now.Add(24*time.Hour)) {
			writeError(w, 400, "scegli un orario nelle prossime 24 ore")
			return
		}
	}
	ctx := r.Context()
	plan := engine.ExtraPlan{Extra: schedule.Extra{Created: now}}
	if *body.Count > 0 {
		state, err := s.o.Store.LatestEstimate(ctx)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		dec := s.o.Cache.Current()
		plan, err = engine.PlanExtra(ctx, s.deps(), now, start, *body.Count, dec, state)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		if preview {
			if r.URL.Query().Get("forecast") == "24h" && plan.Issue == "" {
				f, err := engine.Forecast24(ctx, s.deps(), now, dec, state, &plan.Extra, nil)
				if err != nil {
					s.internal(w, r, err)
					return
				}
				plan.Forecast = &f
			}
			writeJSON(w, http.StatusOK, plan)
			return
		}
		if plan.Issue != "" && plan.Issue != "uncertain" {
			writeJSON(w, http.StatusUnprocessableEntity, plan)
			return
		}
	}
	if err := s.o.Store.SetExtra(ctx, plan.Extra); err != nil {
		s.internal(w, r, err)
		return
	}
	s.o.Changed()
	if plan.Count == 0 {
		writeJSON(w, http.StatusOK, map[string]int{"count": 0})
		return
	}
	writeJSON(w, http.StatusOK, plan)
}
