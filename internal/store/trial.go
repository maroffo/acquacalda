// ABOUTME: Durable one-shot authorization and relay ownership for a bounded field trial.
// ABOUTME: A restart cannot move the start time or rearm a finished trial.

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	Waiting       = "waiting"
	Active        = "active"
	Returning     = "returning"
	Finished      = "finished"
	TrialDuration = 15 * 24 * time.Hour
)

type Trial struct {
	Phase                       string
	Requested, Started, Changed time.Time
	Off                         bool // only an OFF issued by us can authorize a subsequent ON
	Pending                     bool // persisted before a SET, cleared only after readback
	Note                        string
}

func (x Trial) End() time.Time {
	if x.Started.IsZero() {
		return time.Time{}
	}
	return x.Started.Add(TrialDuration)
}

func (s *Store) ArmTrial(ctx context.Context, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO trial(id,requested,phase) VALUES(1,?,?)", at.Unix(), Waiting)
	return err
}

func (s *Store) Trial(ctx context.Context) (Trial, error) {
	var x Trial
	var requested, started, changed int64
	err := s.db.QueryRowContext(ctx, "SELECT requested,started,changed,phase,off,pending,note FROM trial WHERE id=1").Scan(&requested, &started, &changed, &x.Phase, &x.Off, &x.Pending, &x.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return Trial{}, nil
	}
	if err != nil {
		return Trial{}, err
	}
	x.Requested = time.Unix(requested, 0)
	if started > 0 {
		x.Started = time.Unix(started, 0)
	}
	if changed > 0 {
		x.Changed = time.Unix(changed, 0)
	}
	if requested <= 0 || (x.Phase == Active && started < requested) || (x.Phase != Waiting && x.Phase != Active && x.Phase != Returning && x.Phase != Finished) {
		return Trial{}, errors.New("store: invalid trial state")
	}
	return x, nil
}

func (s *Store) SaveTrial(ctx context.Context, x Trial) error {
	start := max(0, x.Started.Unix())
	result, err := s.db.ExecContext(ctx, `UPDATE trial SET started=?,changed=?,phase=?,off=?,pending=?,note=?
 WHERE id=1 AND requested=? AND phase!=? AND (started=0 OR started=?)`,
		start, max(0, x.Changed.Unix()), x.Phase, x.Off, x.Pending, x.Note, x.Requested.Unix(), Finished, start)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("store: trial not writable")
	}
	return nil
}
