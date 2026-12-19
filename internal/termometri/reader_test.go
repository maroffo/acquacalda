// ABOUTME: Tests for the read-only termometri reader on fixture databases with the same schema
// ABOUTME: The fixture stays open for writing in WAL mode, like the termometri app does

package termometri

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	outdoorID = "11111111-2222-3333-4444-555555555555"
	indoorID  = "66666666-7777-8888-9999-000000000000"
)

var t0 = time.Unix(1_800_000_000, 0)

func at(minutes float64) time.Time { return t0.Add(time.Duration(minutes * float64(time.Minute))) }

func unixF(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// fixture is a termometri-like database held open by a writer connection.
type fixture struct {
	path   string
	writer *sql.DB
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "history.sqlite")
	w, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if _, err := w.ExecContext(t.Context(), `
		PRAGMA journal_mode = WAL;
		CREATE TABLE sensor_readings (
			sensor_id TEXT NOT NULL,
			recorded_at REAL NOT NULL,
			temperature REAL NOT NULL,
			humidity INTEGER NOT NULL,
			battery_voltage REAL NOT NULL,
			PRIMARY KEY (sensor_id, recorded_at)
		) WITHOUT ROWID;
		CREATE TABLE weather_hours (
			hour REAL NOT NULL PRIMARY KEY,
			latitude REAL NOT NULL,
			longitude REAL NOT NULL,
			temperature REAL NOT NULL,
			humidity REAL NOT NULL,
			cloud_cover REAL,
			wind_speed REAL,
			precipitation REAL,
			fetched_at REAL NOT NULL,
			uv_index REAL
		) WITHOUT ROWID;`); err != nil {
		t.Fatal(err)
	}
	return &fixture{path: path, writer: w}
}

func (f *fixture) reading(t *testing.T, sensor string, when time.Time, celsius float64) {
	t.Helper()
	if _, err := f.writer.ExecContext(t.Context(), `INSERT INTO sensor_readings VALUES (?, ?, ?, 60, 2.9)`,
		sensor, unixF(when), celsius); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) weather(t *testing.T, hour time.Time, temp, hum float64, cloud, wind, rain, uv any) {
	t.Helper()
	if _, err := f.writer.ExecContext(t.Context(), `INSERT INTO weather_hours VALUES (?, 0.5, 0.5, ?, ?, ?, ?, ?, ?, ?)`,
		unixF(hour), temp, hum, cloud, wind, rain, unixF(hour), uv); err != nil {
		t.Fatal(err)
	}
}

func openReader(t *testing.T, path string) *Reader {
	t.Helper()
	r, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return r
}

func TestOutdoorAt(t *testing.T) {
	const boundaryID = "boundary-sensor"
	f := newFixture(t)
	f.reading(t, outdoorID, at(-60), 3.0)
	f.reading(t, outdoorID, at(-15), 3.5)
	f.reading(t, outdoorID, at(10), 9.0) // after at(0)
	f.reading(t, indoorID, at(-1), 21.0)
	f.reading(t, boundaryID, at(-120), 2.0) // the only reading of this sensor
	r := openReader(t, f.path)

	cases := []struct {
		name   string
		sensor string
		t      time.Time
		want   float64
		wantOK bool
	}{
		{"latest reading before t", outdoorID, at(0), 3.5, true},
		{"reading exactly at t", outdoorID, at(-15), 3.5, true},
		{"later readings ignored", outdoorID, at(-16), 3.0, true},
		{"other sensors ignored", indoorID, at(0), 21.0, true},
		{"reading exactly two hours old", boundaryID, at(0), 2.0, true},
		{"reading older than two hours", boundaryID, at(0).Add(time.Second), 0, false},
		{"only readings after t", boundaryID, at(-121), 0, false},
		{"unknown sensor", "no-such-sensor", at(0), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := r.OutdoorAt(t.Context(), tc.sensor, tc.t)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("OutdoorAt = %v, %v; want %v, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestOutdoorSeries(t *testing.T) {
	f := newFixture(t)
	f.reading(t, outdoorID, at(30), 4.0)
	f.reading(t, outdoorID, at(0).Add(500*time.Millisecond), 3.0)
	f.reading(t, outdoorID, at(-1), 2.0)
	f.reading(t, outdoorID, at(60), 5.0)
	f.reading(t, indoorID, at(10), 20.0)
	r := openReader(t, f.path)

	got, err := r.OutdoorSeries(t.Context(), outdoorID, at(0), at(60))
	if err != nil {
		t.Fatal(err)
	}
	want := []Point{{At: at(0).Add(500 * time.Millisecond), Celsius: 3.0}, {At: at(30), Celsius: 4.0}}
	if len(got) != len(want) {
		t.Fatalf("OutdoorSeries = %+v, want %+v", got, want)
	}
	for i := range want {
		if d := got[i].At.Sub(want[i].At).Abs(); d > time.Microsecond || got[i].Celsius != want[i].Celsius {
			t.Errorf("point %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestWeatherHours(t *testing.T) {
	f := newFixture(t)
	f.weather(t, at(-60), 1, 90, 10.0, 2.0, 0.0, 0.0)
	f.weather(t, at(0), 2, 85, 75.0, 3.5, 0.4, 1.0)
	f.weather(t, at(60), 3, 80, nil, nil, nil, nil)
	f.weather(t, at(120), 4, 70, 0.0, 0.0, 0.0, 2.0)
	r := openReader(t, f.path)

	got, err := r.WeatherHours(t.Context(), at(0), at(120))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("WeatherHours = %+v, want 2 hours", got)
	}
	first := got[0]
	if !first.Hour.Equal(at(0)) || first.TempC != 2 || first.Humidity != 85 {
		t.Errorf("first hour = %+v", first)
	}
	if first.CloudCover == nil || *first.CloudCover != 75 || first.WindSpeed == nil || *first.WindSpeed != 3.5 ||
		first.Precipitation == nil || *first.Precipitation != 0.4 || first.UVIndex == nil || *first.UVIndex != 1 {
		t.Errorf("first hour optional values wrong: %+v", first)
	}
	second := got[1]
	if !second.Hour.Equal(at(60)) || second.CloudCover != nil || second.WindSpeed != nil ||
		second.Precipitation != nil || second.UVIndex != nil {
		t.Errorf("second hour = %+v, want NULLs as nil", second)
	}
}

func TestReaderSeesConcurrentWrites(t *testing.T) {
	f := newFixture(t)
	r := openReader(t, f.path)
	if _, ok, err := r.OutdoorAt(t.Context(), outdoorID, at(0)); err != nil || ok {
		t.Fatalf("empty fixture: ok=%v err=%v", ok, err)
	}
	f.reading(t, outdoorID, at(-1), 6.5)
	got, ok, err := r.OutdoorAt(t.Context(), outdoorID, at(0))
	if err != nil || !ok || got != 6.5 {
		t.Errorf("after a concurrent write OutdoorAt = %v, %v, %v; want 6.5", got, ok, err)
	}
}

func TestReaderWithoutWriter(t *testing.T) {
	f := newFixture(t)
	f.reading(t, outdoorID, at(-1), 7.0)
	if err := f.writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := openReader(t, f.path)
	got, ok, err := r.OutdoorAt(t.Context(), outdoorID, at(0))
	if err != nil || !ok || got != 7.0 {
		t.Errorf("OutdoorAt with the writer closed = %v, %v, %v", got, ok, err)
	}
}

func TestReaderRefusesWrites(t *testing.T) {
	f := newFixture(t)
	r := openReader(t, f.path)
	_, err := r.db.ExecContext(t.Context(), `INSERT INTO sensor_readings VALUES ('x', 1, 1, 1, 1)`)
	if err == nil {
		t.Error("a write through the reader succeeded")
	}
}

func TestOpenMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.sqlite")
	_, err := Open(path)
	if err == nil {
		t.Fatal("want error")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error %v should wrap os.ErrNotExist", err)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("Open created the missing file")
	}
}

func TestOpenPathWithSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Application Support")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "history.sqlite")
	w, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.ExecContext(t.Context(), `CREATE TABLE sensor_readings (sensor_id TEXT, recorded_at REAL, temperature REAL, humidity INTEGER, battery_voltage REAL)`); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := openReader(t, path)
	if _, _, err := r.OutdoorAt(t.Context(), outdoorID, at(0)); err != nil {
		t.Errorf("OutdoorAt on a path with spaces: %v", err)
	}
}

func TestReaderNeverSelectsLocation(t *testing.T) {
	src, err := os.ReadFile("reader.go")
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(src))
	for _, word := range []string{"latitude", "longitude", "select *"} {
		if strings.Contains(lower, word) {
			t.Errorf("reader.go mentions %q: the location must never be read", word)
		}
	}
}
