// ABOUTME: SQLite store of the service: plug samples, calendar events, at-home log, overrides, decisions, errors
// ABOUTME: Times are time.Time in the API and unix seconds in the database; ranges are half-open [from, to)

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const busyTimeoutMS = "5000"

const schema = `
CREATE TABLE IF NOT EXISTS trial (
 id INTEGER PRIMARY KEY CHECK(id=1),
 requested INTEGER NOT NULL,
 started INTEGER NOT NULL DEFAULT 0,
 changed INTEGER NOT NULL DEFAULT 0,
 phase TEXT NOT NULL,
 off INTEGER NOT NULL DEFAULT 0,
 pending INTEGER NOT NULL DEFAULT 0,
 note TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS samples (
	ts INTEGER PRIMARY KEY,
	on_state INTEGER NOT NULL,
	power_w REAL NOT NULL,
	voltage_v REAL,
	current_a REAL
);
CREATE TABLE IF NOT EXISTS calendar_events (
	title TEXT NOT NULL,
	start_ts INTEGER NOT NULL,
	end_ts INTEGER NOT NULL,
	PRIMARY KEY (start_ts, end_ts, title)
);
CREATE TABLE IF NOT EXISTS settings_log (
	ts INTEGER NOT NULL,
	key TEXT NOT NULL,
	value TEXT NOT NULL,
	PRIMARY KEY (ts, key)
);
CREATE TABLE IF NOT EXISTS overrides (
	start_ts INTEGER NOT NULL,
	end_ts INTEGER NOT NULL,
	source TEXT NOT NULL,
	PRIMARY KEY (start_ts, source)
);
CREATE TABLE IF NOT EXISTS shower_changes (
	id INTEGER PRIMARY KEY,
	created INTEGER NOT NULL,
	start_ts INTEGER NOT NULL,
	end_ts INTEGER NOT NULL CHECK(end_ts > start_ts),
	destination INTEGER CHECK(destination >= end_ts),
	expiry INTEGER NOT NULL,
	retired INTEGER
);
CREATE TABLE IF NOT EXISTS extra_showers (
	created INTEGER PRIMARY KEY,
	start_ts INTEGER NOT NULL,
	end_ts INTEGER NOT NULL,
	retired INTEGER,
	count INTEGER NOT NULL CHECK(count IN (1, 2)),
	target INTEGER NOT NULL CHECK(target >= count)
);
CREATE TABLE IF NOT EXISTS decisions (
	ts INTEGER PRIMARY KEY,
	mode TEXT NOT NULL,
	desired_on INTEGER NOT NULL,
	reason TEXT NOT NULL,
	tank_c REAL,
	required_c REAL,
	showers REAL,
	floor INTEGER
);
CREATE TABLE IF NOT EXISTS estimate_state (
 ts INTEGER PRIMARY KEY REFERENCES decisions(ts),
 meter_cutoff INTEGER NOT NULL,
 last_cutoff INTEGER NOT NULL,
 uncertainty TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS shower_reports (
 meter_cutoff INTEGER PRIMARY KEY,
 liters INTEGER NOT NULL,
 applied_liters INTEGER NOT NULL DEFAULT 0 CHECK(applied_liters BETWEEN 0 AND liters),
 applied_wh REAL NOT NULL DEFAULT 0 CHECK(applied_wh >= 0)
);
CREATE TABLE IF NOT EXISTS errors (
	ts INTEGER NOT NULL,
	message TEXT NOT NULL
);
`

const keyAtHome = "at_home"

// Sample is one plug reading. VoltageV and CurrentA are nil when unknown.
type Sample struct {
	At       time.Time
	On       bool
	PowerW   float64
	VoltageV *float64
	CurrentA *float64
}

// Event is a calendar event received from the app.
type Event struct {
	Title      string
	Start, End time.Time
}

// Interval is a half-open time interval [Start, End).
type Interval struct {
	Start, End time.Time
}

// Override is a manual heating request from Source, active in [Start, End).
type Override struct {
	Start, End time.Time
	Source     string
}

// Decision is what the policy decided at one instant; the estimates are nil when unknown.
type Decision struct {
	At        time.Time
	Mode      string
	DesiredOn bool
	Reason    string
	TankC     *float64
	RequiredC *float64
	Showers   *float64
	Floor     *int
	Estimate  *Estimate // optional checkpoint metadata, saved with the decision
}

// Estimate describes the running shadow immediately after a decision.
// At, TankC and On are read from the corresponding decision row.
type Estimate struct {
	At             time.Time
	TankC          float64
	On             bool
	MeterCutoff    time.Time // last physical cutoff already accounted for
	LastCutoff     time.Time // last simulated thermostat cutoff
	Uncertainty    string
	ReportedLiters int     // cumulative reports for this physical cutoff
	AppliedLiters  int     // portion already included in TankC
	AppliedWh      float64 // actual debit, bounded by the energy above inlet temperature
}

// Store is the service database. It is safe for concurrent use.
type Store struct {
	db *sql.DB
}

// Open opens or creates the database at path, creating its directory (mode 0700) when missing.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("store: create directory: %w", err)
	}
	dsn := fileDSN(path, url.Values{
		"_pragma": {"busy_timeout(" + busyTimeoutMS + ")", "journal_mode(WAL)"},
		"_txlock": {"immediate"},
	})
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: create schema in %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// fileDSN builds a SQLite URI for path, escaping characters such as spaces.
func fileDSN(path string, query url.Values) string {
	u := url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	return u.String()
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// InsertSample stores a sample; a sample in the same second replaces the earlier one.
func (s *Store) InsertSample(ctx context.Context, x Sample) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO samples (ts, on_state, power_w, voltage_v, current_a) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (ts) DO UPDATE SET
			on_state = excluded.on_state, power_w = excluded.power_w,
			voltage_v = excluded.voltage_v, current_a = excluded.current_a`,
		x.At.Unix(), boolInt(x.On), x.PowerW, x.VoltageV, x.CurrentA)
	if err != nil {
		return fmt.Errorf("store: insert sample: %w", err)
	}
	return nil
}

// Samples returns the samples in [from, to), oldest first.
func (s *Store) Samples(ctx context.Context, from, to time.Time) ([]Sample, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT ts, on_state, power_w, voltage_v, current_a FROM samples
		WHERE ts >= ? AND ts < ? ORDER BY ts`, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: query samples: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Sample
	for rows.Next() {
		x, err := scanSample(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read samples: %w", err)
	}
	return out, nil
}

// LatestSample returns the most recent sample; ok is false when there are none.
func (s *Store) LatestSample(ctx context.Context) (x Sample, ok bool, err error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT ts, on_state, power_w, voltage_v, current_a FROM samples ORDER BY ts DESC LIMIT 1`)
	x, err = scanSample(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Sample{}, false, nil
	}
	if err != nil {
		return Sample{}, false, err
	}
	return x, true, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanSample(r scanner) (Sample, error) {
	var ts int64
	var x Sample
	if err := r.Scan(&ts, &x.On, &x.PowerW, &x.VoltageV, &x.CurrentA); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Sample{}, err
		}
		return Sample{}, fmt.Errorf("store: scan sample: %w", err)
	}
	x.At = time.Unix(ts, 0)
	return x, nil
}

// ReplaceEvents deletes the events overlapping [from, to) and stores events in their place, atomically.
// Every event must have End after Start and overlap [from, to).
func (s *Store) ReplaceEvents(ctx context.Context, from, to time.Time, events []Event) error {
	f, t := from.Unix(), to.Unix()
	if t <= f {
		return fmt.Errorf("store: replace events: interval [%v, %v) is empty", from, to)
	}
	for i, e := range events {
		start, end := e.Start.Unix(), e.End.Unix()
		if end <= start {
			return fmt.Errorf("store: replace events: event %d ends at or before its start", i)
		}
		if start >= t || end <= f {
			return fmt.Errorf("store: replace events: event %d does not overlap [%v, %v)", i, from, to)
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: replace events: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE start_ts < ? AND end_ts > ?`, t, f); err != nil {
		return fmt.Errorf("store: replace events: delete: %w", err)
	}
	for _, e := range events {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO calendar_events (title, start_ts, end_ts) VALUES (?, ?, ?)`,
			e.Title, e.Start.Unix(), e.End.Unix()); err != nil {
			return fmt.Errorf("store: replace events: insert: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: replace events: commit: %w", err)
	}
	return nil
}

// Events returns the events overlapping [from, to), ordered by start, end and title.
func (s *Store) Events(ctx context.Context, from, to time.Time) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT title, start_ts, end_ts FROM calendar_events
		WHERE start_ts < ? AND end_ts > ? ORDER BY start_ts, end_ts, title`, to.Unix(), from.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: query events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Event
	for rows.Next() {
		var e Event
		var start, end int64
		if err := rows.Scan(&e.Title, &start, &end); err != nil {
			return nil, fmt.Errorf("store: scan event: %w", err)
		}
		e.Start, e.End = time.Unix(start, 0), time.Unix(end, 0)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read events: %w", err)
	}
	return out, nil
}

// SetAtHome replaces the current setting and its optional exclusive end atomically.
// The only future entry is the scheduled off event. All earlier history stays intact.
func (s *Store) SetAtHome(ctx context.Context, at time.Time, on bool, end time.Time) error {
	if !end.IsZero() && (!on || end.Unix() <= at.Unix()) {
		return errors.New("store: invalid at-home expiry")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin at home: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM settings_log WHERE key = ? AND ts >= ?`, keyAtHome, at.Unix()); err != nil {
		return fmt.Errorf("store: replace at home: %w", err)
	}
	const insert = `INSERT INTO settings_log (ts, key, value) VALUES (?, ?, ?)`
	if _, err := tx.ExecContext(ctx, insert, at.Unix(), keyAtHome, boolText(on)); err != nil {
		return fmt.Errorf("store: set at home: %w", err)
	}
	if !end.IsZero() {
		if _, err := tx.ExecContext(ctx, insert, end.Unix(), keyAtHome, boolText(false)); err != nil {
			return fmt.Errorf("store: expire at home: %w", err)
		}
	}
	return tx.Commit()
}

// AtHome reads the effective switch and next off event in one snapshot.
// A zero end means there is no scheduled expiry.
func (s *Store) AtHome(ctx context.Context, at time.Time) (bool, time.Time, error) {
	var value string
	var end sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT value, (SELECT MIN(ts) FROM settings_log WHERE key = ? AND ts > ? AND value = 'false')
		FROM settings_log WHERE key = ? AND ts <= ? ORDER BY ts DESC LIMIT 1`,
		keyAtHome, at.Unix(), keyAtHome, at.Unix()).Scan(&value, &end)
	if errors.Is(err, sql.ErrNoRows) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, fmt.Errorf("store: read at home: %w", err)
	}
	on, err := parseBoolText(value)
	if on && end.Valid {
		return true, time.Unix(end.Int64, 0), nil
	}
	return on, time.Time{}, err
}

// AtHomeIntervals returns the parts of [from, to) during which the at-home switch was on.
func (s *Store) AtHomeIntervals(ctx context.Context, from, to time.Time) ([]Interval, error) {
	var initial string
	err := s.db.QueryRowContext(ctx, `
		SELECT value FROM settings_log WHERE key = ? AND ts <= ? ORDER BY ts DESC LIMIT 1`,
		keyAtHome, from.Unix()).Scan(&initial)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: at home before %v: %w", from, err)
	}
	on := false
	if initial != "" {
		if on, err = parseBoolText(initial); err != nil {
			return nil, err
		}
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT ts, value FROM settings_log WHERE key = ? AND ts > ? AND ts < ? ORDER BY ts`,
		keyAtHome, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: query at home: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Interval
	start := from
	for rows.Next() {
		var ts int64
		var value string
		if err := rows.Scan(&ts, &value); err != nil {
			return nil, fmt.Errorf("store: scan at home: %w", err)
		}
		next, err := parseBoolText(value)
		if err != nil {
			return nil, err
		}
		if next == on {
			continue
		}
		if on {
			out = append(out, Interval{Start: start, End: time.Unix(ts, 0)})
		} else {
			start = time.Unix(ts, 0)
		}
		on = next
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read at home: %w", err)
	}
	if on {
		out = append(out, Interval{Start: start, End: to})
	}
	return out, nil
}

// AddOverride records a manual heating request; the same start and source updates its end.
func (s *Store) AddOverride(ctx context.Context, start, end time.Time, source string) error {
	if end.Unix() <= start.Unix() {
		return errors.New("store: add override: end must be after start")
	}
	if strings.TrimSpace(source) == "" {
		return errors.New("store: add override: empty source")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO overrides (start_ts, end_ts, source) VALUES (?, ?, ?)
		ON CONFLICT (start_ts, source) DO UPDATE SET end_ts = excluded.end_ts`,
		start.Unix(), end.Unix(), source)
	if err != nil {
		return fmt.Errorf("store: add override: %w", err)
	}
	return nil
}

// Overrides returns the overrides overlapping [from, to), ordered by start and source.
func (s *Store) Overrides(ctx context.Context, from, to time.Time) ([]Override, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT start_ts, end_ts, source FROM overrides
		WHERE start_ts < ? AND end_ts > ? ORDER BY start_ts, source`, to.Unix(), from.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: query overrides: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Override
	for rows.Next() {
		var o Override
		var start, end int64
		if err := rows.Scan(&start, &end, &o.Source); err != nil {
			return nil, fmt.Errorf("store: scan override: %w", err)
		}
		o.Start, o.End = time.Unix(start, 0), time.Unix(end, 0)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read overrides: %w", err)
	}
	return out, nil
}

// ReportShower adds to the active interval only if the caller still sees its
// latest total. Concurrent retries and requests for a closed interval cannot add twice.
func (s *Store) ReportShower(ctx context.Context, cutoff time.Time, before, liters int) (bool, error) {
	ts := cutoff.Unix()
	res, err := s.db.ExecContext(ctx, `
  INSERT INTO shower_reports(meter_cutoff,liters)
  SELECT ?, ? WHERE (SELECT meter_cutoff FROM estimate_state ORDER BY ts DESC LIMIT 1) = ?
  AND COALESCE((SELECT liters FROM shower_reports WHERE meter_cutoff = ?), 0) = ?
  ON CONFLICT(meter_cutoff) DO UPDATE SET liters=excluded.liters`, ts, before+liters, ts, ts, before)
	if err != nil {
		return false, fmt.Errorf("store: report shower: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// InsertDecision stores a decision; a decision in the same second replaces the earlier one.
func (s *Store) InsertDecision(ctx context.Context, d Decision) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin decision: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `
  INSERT INTO decisions (ts, mode, desired_on, reason, tank_c, required_c, showers, floor)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (ts) DO UPDATE SET
			mode = excluded.mode, desired_on = excluded.desired_on, reason = excluded.reason,
			tank_c = excluded.tank_c, required_c = excluded.required_c,
			showers = excluded.showers, floor = excluded.floor`,
		d.At.Unix(), d.Mode, boolInt(d.DesiredOn), d.Reason, d.TankC, d.RequiredC, d.Showers, d.Floor)
	if err != nil {
		return fmt.Errorf("store: insert decision: %w", err)
	}
	if state := d.Estimate; state != nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO estimate_state(ts,meter_cutoff,last_cutoff,uncertainty)
   VALUES(?,?,?,?) ON CONFLICT(ts) DO UPDATE SET meter_cutoff=excluded.meter_cutoff,
   last_cutoff=excluded.last_cutoff,uncertainty=excluded.uncertainty`,
			d.At.Unix(), state.MeterCutoff.Unix(), state.LastCutoff.Unix(), state.Uncertainty)
		if err == nil && state.AppliedLiters > 0 {
			// Leave any report that arrived during evaluation pending for the next pass.
			_, err = tx.ExecContext(ctx, `UPDATE shower_reports SET applied_liters=?, applied_wh=? WHERE meter_cutoff=?`, state.AppliedLiters, state.AppliedWh, state.MeterCutoff.Unix())
		}
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM estimate_state WHERE ts=?", d.At.Unix())
	}
	if err != nil {
		return fmt.Errorf("store: checkpoint: %w", err)
	}
	return tx.Commit()
}

// LatestEstimate skips decisions from older versions that used retrospective heat.
// Zero time means that the running shadow has not been initialized yet.
func (s *Store) LatestEstimate(ctx context.Context) (Estimate, error) {
	var state Estimate
	var ts, meter, cutoff int64
	err := s.db.QueryRowContext(ctx, `SELECT e.ts,d.tank_c,d.desired_on,e.meter_cutoff,e.last_cutoff,e.uncertainty,
  COALESCE(r.liters,0),COALESCE(r.applied_liters,0),COALESCE(r.applied_wh,0)
  FROM estimate_state e JOIN decisions d ON d.ts=e.ts
  LEFT JOIN shower_reports r ON r.meter_cutoff=e.meter_cutoff
  ORDER BY e.ts DESC LIMIT 1`).Scan(&ts, &state.TankC, &state.On, &meter, &cutoff, &state.Uncertainty,
		&state.ReportedLiters, &state.AppliedLiters, &state.AppliedWh)
	if errors.Is(err, sql.ErrNoRows) {
		return Estimate{}, nil
	}
	if err != nil {
		return Estimate{}, fmt.Errorf("store: latest estimate: %w", err)
	}
	state.At = time.Unix(ts, 0)
	state.MeterCutoff = time.Unix(meter, 0)
	state.LastCutoff = time.Unix(cutoff, 0)
	return state, nil
}

// LogError records an error message. Callers must not pass secrets.
func (s *Store) LogError(ctx context.Context, at time.Time, message string) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO errors (ts, message) VALUES (?, ?)`, at.Unix(), message); err != nil {
		return fmt.Errorf("store: log error: %w", err)
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func parseBoolText(s string) (bool, error) {
	switch s {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("store: at_home value %q, want true or false", s)
	}
}

// SetExtra replaces the one outstanding reservation or cancels it with count zero.
// Retain the old deadline so cancellation cannot rewrite past preheating.
func (s *Store) SetExtra(ctx context.Context, x schedule.Extra) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	at := x.Created.Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE extra_showers SET retired = ?
		WHERE retired IS NULL AND end_ts > ?`, at, at); err != nil {
		return err
	}
	if x.Count != 0 {
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO extra_showers
			(created, start_ts, end_ts, count, target) VALUES (?, ?, ?, ?, ?)`,
			at, x.Start.Unix(), x.End.Unix(), x.Count, x.Target)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Extras includes future reservations already known during [from, to).
func (s *Store) Extras(ctx context.Context, from, to time.Time) ([]schedule.Extra, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT created, start_ts, end_ts, retired, count, target
		FROM extra_showers WHERE created < ? AND end_ts > ? AND (retired IS NULL OR retired > ?)
		ORDER BY created`, to.Unix(), from.Unix(), from.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []schedule.Extra
	for rows.Next() {
		var x schedule.Extra
		var created, start, end int64
		var retired sql.NullInt64
		if err := rows.Scan(&created, &start, &end, &retired, &x.Count, &x.Target); err != nil {
			return nil, err
		}
		x.Created, x.Start, x.End = time.Unix(created, 0), time.Unix(start, 0), time.Unix(end, 0)
		if retired.Valid {
			x.Retired = time.Unix(retired.Int64, 0)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
