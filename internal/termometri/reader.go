// ABOUTME: Read-only access to the termometri app database: outdoor temperature and hourly weather
// ABOUTME: Opens with mode=ro while the app keeps writing in WAL mode; the stored location is never read

package termometri

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// maxReadingAge is how old an outdoor reading may be and still count as the current temperature.
const maxReadingAge = 2 * time.Hour

// Point is one temperature reading.
type Point struct {
	At      time.Time
	Celsius float64
}

// WeatherHour is one hour of weather; optional values are nil when the source has none.
type WeatherHour struct {
	Hour          time.Time
	TempC         float64
	Humidity      float64
	CloudCover    *float64
	WindSpeed     *float64
	Precipitation *float64
	UVIndex       *float64
}

// Reader reads the termometri database. It is safe for concurrent use.
type Reader struct {
	db *sql.DB
}

// Open opens the termometri database at path read-only. It never creates or modifies the file.
func Open(path string) (*Reader, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("termometri: %w", err)
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{
		"mode":    {"ro"},
		"_pragma": {"busy_timeout(5000)"},
	}.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("termometri: open %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("termometri: open %s: %w", path, err)
	}
	return &Reader{db: db}, nil
}

// Close closes the database.
func (r *Reader) Close() error {
	return r.db.Close()
}

// OutdoorAt returns the latest temperature of sensorID recorded in [t-2h, t]; ok is false when there is none.
func (r *Reader) OutdoorAt(ctx context.Context, sensorID string, t time.Time) (celsius float64, ok bool, err error) {
	err = r.db.QueryRowContext(ctx, `
		SELECT temperature FROM sensor_readings
		WHERE sensor_id = ? AND recorded_at <= ? AND recorded_at >= ?
		ORDER BY recorded_at DESC LIMIT 1`,
		sensorID, unixSeconds(t), unixSeconds(t.Add(-maxReadingAge))).Scan(&celsius)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("termometri: outdoor temperature: %w", err)
	}
	return celsius, true, nil
}

// OutdoorSeries returns the temperatures of sensorID recorded in [from, to), oldest first.
func (r *Reader) OutdoorSeries(ctx context.Context, sensorID string, from, to time.Time) ([]Point, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT recorded_at, temperature FROM sensor_readings
		WHERE sensor_id = ? AND recorded_at >= ? AND recorded_at < ?
		ORDER BY recorded_at`,
		sensorID, unixSeconds(from), unixSeconds(to))
	if err != nil {
		return nil, fmt.Errorf("termometri: outdoor series: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Point
	for rows.Next() {
		var ts float64
		var p Point
		if err := rows.Scan(&ts, &p.Celsius); err != nil {
			return nil, fmt.Errorf("termometri: scan reading: %w", err)
		}
		p.At = fromUnixSeconds(ts)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("termometri: read readings: %w", err)
	}
	return out, nil
}

// WeatherHours returns the weather hours starting in [from, to), oldest first.
func (r *Reader) WeatherHours(ctx context.Context, from, to time.Time) ([]WeatherHour, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT hour, temperature, humidity, cloud_cover, wind_speed, precipitation, uv_index
		FROM weather_hours WHERE hour >= ? AND hour < ? ORDER BY hour`,
		unixSeconds(from), unixSeconds(to))
	if err != nil {
		return nil, fmt.Errorf("termometri: weather hours: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []WeatherHour
	for rows.Next() {
		var hour float64
		var w WeatherHour
		if err := rows.Scan(&hour, &w.TempC, &w.Humidity, &w.CloudCover, &w.WindSpeed, &w.Precipitation, &w.UVIndex); err != nil {
			return nil, fmt.Errorf("termometri: scan weather hour: %w", err)
		}
		w.Hour = fromUnixSeconds(hour)
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("termometri: read weather hours: %w", err)
	}
	return out, nil
}

// unixSeconds converts t to the fractional unix seconds termometri stores.
func unixSeconds(t time.Time) float64 {
	return float64(t.UnixNano()) / 1e9
}

func fromUnixSeconds(s float64) time.Time {
	sec, frac := math.Modf(s)
	return time.Unix(int64(sec), int64(math.Round(frac*1e9)))
}
