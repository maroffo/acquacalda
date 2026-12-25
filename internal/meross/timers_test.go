// ABOUTME: Exercises timer verification through signed reads on a synthetic plug.
// ABOUTME: Missing fields, wrong schedules and clock drift must block a trial.

package meross

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDailyTimers(t *testing.T) {
	const timer = `{"timerx":{"id":"a","enable":1,"type":1,"channel":0,"week":255,"sunOffset":0,"duration":0,"time":17,"extend":{"toggle":{"onoff":1}}}}`
	for _, tc := range []struct {
		old, replacement string
		skew             int
	}{
		{"", "", 0}, {"", "", 300}, {`"enable":1`, `"enable":0`, 0}, {`"week":255`, `"week":254`, 0},
		{`"channel":0,`, "", 0}, {`"onoff":1`, `"onoff":0`, 0}, {`"duration":0`, `"duration":1`, 0},
		{`"time":17`, `"time":18`, 0}, {`"id":"a"`, `"id":"b"`, 0},
	} {
		plug := newFakePlug(t, func(r fakeRequest) (int, string) {
			if r.Header.Method != "GET" {
				t.Error("timer verification wrote to plug")
			}
			var result string
			switch r.Header.Namespace {
			case "Appliance.System.Time":
				result = fmt.Sprintf(`{"time":{"timestamp":%d,"timezone":"UTC"}}`, testUnix+tc.skew)
			case "Appliance.Digest.TimerX":
				result = `{"digest":[{"id":"a"}]}`
			case "Appliance.Control.TimerX":
				if string(r.Payload) != `{"timerx":{"id":"a"}}` {
					t.Error("wrong timer selector")
				}
				result = strings.Replace(timer, tc.old, tc.replacement, 1)
			default:
				t.Error("unexpected request")
			}
			return 200, ack("GETACK", r.Header.Namespace, result)
		})
		err := newTestClient(plug.host()).VerifyTimers(t.Context(), []int{17}, time.UTC)
		if (err == nil) != (tc.old == "" && tc.skew == 0) {
			t.Errorf("verification %+v: %v", tc, err)
		}
	}
}
