// ABOUTME: Imports plug samples from the Python logger database, opened read-only, into the store
// ABOUTME: Converts mW, dV and mA to W, V and A; idempotent because existing seconds are left untouched

package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
)

// ImportLogger copies the samples of the Python logger database at path into the store and
// returns how many were new. The source is opened read-only; rows without on/off state or
// power are skipped, and seconds already in the store are kept as they are.
func (s *Store) ImportLogger(ctx context.Context, path string) (inserted int, err error) {
	if _, err := os.Stat(path); err != nil {
		return 0, fmt.Errorf("import logger: %w", err)
	}
	src, err := openReadOnly(path)
	if err != nil {
		return 0, fmt.Errorf("import logger: open %s: %w", path, err)
	}
	defer func() { _ = src.Close() }()

	rows, err := src.QueryContext(ctx, `
		SELECT ts, onoff, power_raw, voltage_raw, current_raw FROM samples
		WHERE onoff IS NOT NULL AND power_raw IS NOT NULL ORDER BY ts`)
	if err != nil {
		return 0, fmt.Errorf("import logger: query %s: %w", path, err)
	}
	defer func() { _ = rows.Close() }()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("import logger: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO samples (ts, on_state, power_w, voltage_v, current_a) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, fmt.Errorf("import logger: prepare: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var ts int64
		var onoff, powerMW float64
		var voltageDV, currentMA *float64
		if err := rows.Scan(&ts, &onoff, &powerMW, &voltageDV, &currentMA); err != nil {
			return 0, fmt.Errorf("import logger: scan: %w", err)
		}
		res, err := stmt.ExecContext(ctx, ts, boolInt(onoff != 0), powerMW/1000, scaled(voltageDV, 10), scaled(currentMA, 1000))
		if err != nil {
			return 0, fmt.Errorf("import logger: insert sample %d: %w", ts, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("import logger: rows affected: %w", err)
		}
		inserted += int(n)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("import logger: read %s: %w", path, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("import logger: commit: %w", err)
	}
	return inserted, nil
}

// openReadOnly opens a database that another process writes: SQLite refuses every write
// and never creates the file.
func openReadOnly(path string) (*sql.DB, error) {
	return sql.Open("sqlite", fileDSN(path, url.Values{
		"mode":    {"ro"},
		"_pragma": {"busy_timeout(" + busyTimeoutMS + ")"},
	}))
}

// scaled divides a nullable raw value by div, keeping NULL as nil.
func scaled(raw *float64, div float64) *float64 {
	if raw == nil {
		return nil
	}
	v := *raw / div
	return &v
}
