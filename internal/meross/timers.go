// ABOUTME: Reads the device clock and individual TimerX rules without changing them.
// ABOUTME: Only fixed daily ON rules on the heater channel qualify as independent recovery.

package meross

import (
	"context"
	"errors"
	"time"
)

type timerRule struct {
	ID                                 string
	Enable, Type, Week                 int
	Channel, Time, SunOffset, Duration *int
	Extend                             struct{ Toggle struct{ OnOff int } }
}

// VerifyTimers requires exactly the expected active rules, in local minutes of day.
func (c *Client) VerifyTimers(ctx context.Context, minutes []int, loc *time.Location) error {
	var clock struct {
		Time struct {
			Timestamp int64
			Timezone  string
		}
	}
	if err := c.call(ctx, "GET", "Appliance.System.Time", nil, &clock); err != nil {
		return err
	}
	device, err := time.LoadLocation(clock.Time.Timezone)
	now := c.now()
	if err != nil || clock.Time.Timezone == "" || now.Sub(time.Unix(clock.Time.Timestamp, 0)).Abs() > time.Minute {
		return errors.New("meross: invalid device clock")
	}
	_, here := now.In(loc).Zone()
	_, there := now.In(device).Zone()
	if here != there {
		return errors.New("meross: wrong device timezone")
	}
	var list struct{ Digest []struct{ ID string } }
	if err := c.call(ctx, "GET", "Appliance.Digest.TimerX", nil, &list); err != nil {
		return err
	}
	invalid := errors.New("meross: unconfirmed daily timers")
	if len(minutes) == 0 || len(list.Digest) > 32 {
		return invalid
	}
	remaining := map[int]bool{}
	for _, m := range minutes {
		if m < 0 || m >= 1440 || remaining[m] {
			return invalid
		}
		remaining[m] = true
	}
	for _, item := range list.Digest {
		if item.ID == "" {
			return invalid
		}
		var data struct{ TimerX timerRule }
		query := map[string]any{"timerx": map[string]string{"id": item.ID}}
		if err := c.call(ctx, "GET", "Appliance.Control.TimerX", query, &data); err != nil {
			return err
		}
		r := data.TimerX
		if r.ID != item.ID {
			return invalid
		}
		if r.Enable == 0 {
			continue
		}
		if r.Enable != 1 || r.Type != 1 || r.Week != 255 || r.Channel == nil || *r.Channel != 0 || r.Time == nil || !remaining[*r.Time] ||
			r.SunOffset == nil || *r.SunOffset != 0 || r.Duration == nil || *r.Duration != 0 || r.Extend.Toggle.OnOff != 1 {
			return invalid
		}
		delete(remaining, *r.Time)
	}
	if len(remaining) != 0 {
		return invalid
	}
	return nil
}
