// ABOUTME: Persists both halves of a shower postponement in a single SQLite row.
// ABOUTME: Restoration preserves the prior decision history and expires automatically.

package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
)

func (s *Store) AddChange(ctx context.Context, c schedule.Change) (int64, error) {
	var to any
	if !c.To.IsZero() {
		to = c.To.Unix()
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO shower_changes(created,start_ts,end_ts,destination,expiry) VALUES (?,?,?,?,?)`,
		c.Created.Unix(), c.Start.Unix(), c.End.Unix(), to, c.Expiry().Unix())
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (s *Store) RestoreChange(ctx context.Context, id int64, now time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE shower_changes SET retired=? WHERE id=? AND retired IS NULL AND expiry>?`, now.Unix(), id, now.Unix())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) Changes(ctx context.Context, from, to time.Time) ([]schedule.Change, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,created,start_ts,end_ts,destination,retired FROM shower_changes
		WHERE created < ? AND expiry > ? AND (retired IS NULL OR retired > ?) ORDER BY id`, to.Unix(), from.Unix(), from.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []schedule.Change
	for rows.Next() {
		var c schedule.Change
		var created, start, end int64
		var dest, retired sql.NullInt64
		if err := rows.Scan(&c.ID, &created, &start, &end, &dest, &retired); err != nil {
			return nil, err
		}
		c.Created, c.Start, c.End = time.Unix(created, 0), time.Unix(start, 0), time.Unix(end, 0)
		if dest.Valid {
			c.To = time.Unix(dest.Int64, 0)
		}
		if retired.Valid {
			c.Retired = time.Unix(retired.Int64, 0)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
