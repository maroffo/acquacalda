// ABOUTME: Tests for importing samples from the Python logger database into the store
// ABOUTME: Uses fixture logger databases in temporary directories, made read-only to prove the import never writes

package store

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// loggerRow is one row of the Python logger's samples table; nil means NULL.
type loggerRow struct {
	ts                       int64
	onoff, power, volt, curr *int64
}

func i64(v int64) *int64 { return &v }

func writeLoggerFixture(t *testing.T, rows []loggerRow) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "logger.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `CREATE TABLE samples (
		ts INTEGER PRIMARY KEY, onoff INTEGER, power_raw INTEGER, voltage_raw INTEGER, current_raw INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := db.ExecContext(ctx, `INSERT INTO samples VALUES (?, ?, ?, ?, ?)`, r.ts, r.onoff, r.power, r.volt, r.curr); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// makeReadOnly removes write permission from the fixture and its directory for the rest of the test.
func makeReadOnly(t *testing.T, path string) {
	t.Helper()
	dir := filepath.Dir(path)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(dir, 0o755)
		_ = os.Chmod(path, 0o644)
	})
}

func TestImportLogger(t *testing.T) {
	base := t0.Unix()
	src := writeLoggerFixture(t, []loggerRow{
		{base, i64(1), i64(1_240_500), i64(2_301), i64(5_390)},
		{base + 30, i64(1), i64(0), i64(2_310), i64(0)},
		{base + 60, i64(0), i64(0), nil, nil},
		{base + 90, nil, i64(1_000), i64(2_300), i64(10)}, // no on/off state: skipped
		{base + 120, i64(1), nil, i64(2_300), i64(10)},    // no power: skipped
	})
	before, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	makeReadOnly(t, src)

	s := openTest(t)
	ctx := t.Context()
	n, err := s.ImportLogger(ctx, src)
	if err != nil {
		t.Fatalf("ImportLogger: %v", err)
	}
	if n != 3 {
		t.Errorf("inserted = %d, want 3", n)
	}

	got, err := s.Samples(ctx, t0, t0.Add(10*60e9))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("samples = %+v, want 3", got)
	}
	first := got[0]
	if !first.At.Equal(t0) || !first.On || first.PowerW != 1240.5 ||
		first.VoltageV == nil || *first.VoltageV != 230.1 || first.CurrentA == nil || *first.CurrentA != 5.39 {
		t.Errorf("first sample = %+v (V=%v A=%v), want on, 1240.5 W, 230.1 V, 5.39 A", first, deref(first.VoltageV), deref(first.CurrentA))
	}
	if got[2].On || got[2].VoltageV != nil || got[2].CurrentA != nil {
		t.Errorf("third sample = %+v, want off with NULL voltage and current", got[2])
	}

	again, err := s.ImportLogger(ctx, src)
	if err != nil {
		t.Fatalf("second ImportLogger: %v", err)
	}
	if again != 0 {
		t.Errorf("second import inserted %d, want 0", again)
	}

	after, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the logger database changed during import")
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestImportLoggerKeepsExistingSamples(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.InsertSample(ctx, Sample{At: t0, On: true, PowerW: 999}); err != nil {
		t.Fatal(err)
	}
	src := writeLoggerFixture(t, []loggerRow{
		{t0.Unix(), i64(1), i64(1_240_000), i64(2_300), i64(5_000)},
		{t0.Unix() + 30, i64(1), i64(1_240_000), i64(2_300), i64(5_000)},
	})
	n, err := s.ImportLogger(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("inserted = %d, want 1", n)
	}
	got, _, err := s.LatestSample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Samples(ctx, t0, t0.Add(1e9))
	if err != nil || len(first) != 1 || first[0].PowerW != 999 {
		t.Errorf("existing sample overwritten: %+v, %v", first, err)
	}
	if got.PowerW != 1240 {
		t.Errorf("latest sample = %+v", got)
	}
}

func TestOpenReadOnlyRefusesWrites(t *testing.T) {
	src := writeLoggerFixture(t, []loggerRow{{t0.Unix(), i64(1), i64(1), i64(1), i64(1)}})
	db, err := openReadOnly(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM samples`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("read through the read-only connection: n=%d err=%v", n, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO samples VALUES (1, 1, 1, 1, 1)`); err == nil {
		t.Error("a write through the read-only connection succeeded on a writable file")
	}

	missing := filepath.Join(t.TempDir(), "missing.sqlite")
	mdb, err := openReadOnly(missing)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mdb.Close() }()
	if err := mdb.PingContext(ctx); err == nil {
		t.Error("opening a missing file read-only succeeded")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Error("opening read-only created the file")
	}
}

func TestImportLoggerMissingFile(t *testing.T) {
	s := openTest(t)
	path := filepath.Join(t.TempDir(), "missing.sqlite")
	_, err := s.ImportLogger(t.Context(), path)
	if err == nil {
		t.Fatal("want error")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error %v should wrap os.ErrNotExist", err)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("ImportLogger created the missing source file")
	}
}

func TestImportLoggerWrongSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE something (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := openTest(t)
	if _, err := s.ImportLogger(t.Context(), path); err == nil {
		t.Fatal("want error for a database without a samples table")
	}
}

// TestImportLoggerFromLiveWAL (review R11): the logger may keep its database open in WAL mode;
// rows still in the write-ahead log, not yet checkpointed, are imported too. Opening a WAL
// database read-only needs its directory to be writable (SQLite creates the -shm file): the
// README says so.
func TestImportLoggerFromLiveWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logger.sqlite")
	writer, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	writer.SetMaxOpenConns(1) // one connection keeps the WAL open, as the logger does
	ctx := t.Context()
	if _, err := writer.ExecContext(ctx, `PRAGMA journal_mode = WAL; PRAGMA wal_autocheckpoint = 0;
		CREATE TABLE samples (ts INTEGER PRIMARY KEY, onoff INTEGER, power_raw INTEGER, voltage_raw INTEGER, current_raw INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if _, err := writer.ExecContext(ctx, `INSERT INTO samples VALUES (?, 1, 1240000, 2300, 5400)`, 1_800_000_000+30*i); err != nil {
			t.Fatal(err)
		}
	}
	if fi, err := os.Stat(path + "-wal"); err != nil || fi.Size() == 0 {
		t.Fatalf("setup: the rows should still be in the WAL file (%v)", err)
	}

	s := openTest(t)
	n, err := s.ImportLogger(ctx, path)
	if err != nil || n != 3 {
		t.Fatalf("ImportLogger = %d, %v; want the 3 rows of the live WAL database", n, err)
	}
	// The writer can keep writing after the import.
	if _, err := writer.ExecContext(ctx, `INSERT INTO samples VALUES (1800000090, 0, 0, 2300, 0)`); err != nil {
		t.Errorf("the logger could not write after the import: %v", err)
	}
}
