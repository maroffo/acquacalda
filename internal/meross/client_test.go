// ABOUTME: Tests for the signed Meross local HTTP client against a fake plug
// ABOUTME: The fake recomputes the signature; error cases prove the key never appears in errors

package meross

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testKey   = "test-key-not-a-real-secret-0042"
	testMsgID = "0123456789abcdef0123456789abcdef"
	testUnix  = 1_800_000_000
)

type fakeRequest struct {
	Header struct {
		MessageID      string `json:"messageId"`
		Method         string `json:"method"`
		From           string `json:"from"`
		Namespace      string `json:"namespace"`
		Timestamp      int64  `json:"timestamp"`
		Sign           string `json:"sign"`
		PayloadVersion int    `json:"payloadVersion"`
	} `json:"header"`
	Payload json.RawMessage `json:"payload"`
}

// fakePlug is an httptest server that checks every request like the device would.
type fakePlug struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	got   []fakeRequest
	reply func(req fakeRequest) (status int, body string)
}

func newFakePlug(t *testing.T, reply func(req fakeRequest) (int, string)) *fakePlug {
	t.Helper()
	f := &fakePlug{t: t, reply: reply}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePlug) host() string { return strings.TrimPrefix(f.srv.URL, "http://") }

func (f *fakePlug) requests() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.got...)
}

func (f *fakePlug) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/config" {
		f.t.Errorf("request %s %s, want POST /config", r.Method, r.URL.Path)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		f.t.Errorf("Content-Type = %q, want application/json", ct)
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read body: %v", err)
		return
	}
	if strings.Contains(string(raw), testKey) {
		f.t.Errorf("request body contains the key in clear")
	}
	var req fakeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		f.t.Errorf("request is not JSON: %v", err)
		return
	}
	f.mu.Lock()
	f.got = append(f.got, req)
	f.mu.Unlock()

	h := req.Header
	sum := md5.Sum([]byte(h.MessageID + testKey + strconv.FormatInt(h.Timestamp, 10)))
	if h.Sign != hex.EncodeToString(sum[:]) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"header":{"method":"ERROR","namespace":%q},"payload":{"error":{"code":5001,"detail":"sign error"}}}`, h.Namespace)
		return
	}
	status, body := f.reply(req)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func ack(method, namespace, payload string) string {
	return fmt.Sprintf(`{"header":{"messageId":"x","method":%q,"namespace":%q,"payloadVersion":1,"timestamp":1},"payload":%s}`,
		method, namespace, payload)
}

func newTestClient(host string, opts ...Option) *Client {
	base := []Option{
		WithClock(func() time.Time { return time.Unix(testUnix, 0) }),
		WithMessageIDs(func() string { return testMsgID }),
	}
	return New(host, testKey, 2*time.Second, append(base, opts...)...)
}

func TestStateSendsSignedRequest(t *testing.T) {
	plug := newFakePlug(t, func(req fakeRequest) (int, string) {
		return 200, ack("GETACK", req.Header.Namespace, `{"all":{"digest":{"togglex":[{"channel":0,"onoff":1,"lmTime":1}]}}}`)
	})
	on, err := newTestClient(plug.host()).State(t.Context())
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !on {
		t.Error("State = off, want on")
	}

	reqs := plug.requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	h := reqs[0].Header
	want := []struct {
		name      string
		got, want any
	}{
		{"messageId", h.MessageID, testMsgID},
		{"method", h.Method, "GET"},
		{"from", h.From, "http://" + plug.host() + "/config"},
		{"namespace", h.Namespace, "Appliance.System.All"},
		{"timestamp", h.Timestamp, int64(testUnix)},
		{"payloadVersion", h.PayloadVersion, 1},
		{"payload", string(reqs[0].Payload), "{}"},
	}
	for _, w := range want {
		if w.got != w.want {
			t.Errorf("header %s = %v, want %v", w.name, w.got, w.want)
		}
	}
}

func TestStateOff(t *testing.T) {
	plug := newFakePlug(t, func(req fakeRequest) (int, string) {
		return 200, ack("GETACK", req.Header.Namespace, `{"all":{"digest":{"togglex":[{"channel":0,"onoff":0}]}}}`)
	})
	on, err := newTestClient(plug.host()).State(t.Context())
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if on {
		t.Error("State = on, want off")
	}
}

func TestElectricityConvertsUnits(t *testing.T) {
	plug := newFakePlug(t, func(req fakeRequest) (int, string) {
		if req.Header.Namespace != "Appliance.Control.Electricity" || req.Header.Method != "GET" {
			t.Errorf("got %s %s", req.Header.Method, req.Header.Namespace)
		}
		return 200, ack("GETACK", req.Header.Namespace, `{"electricity":{"channel":0,"current":5230,"voltage":2312,"power":1205000}}`)
	})
	r, err := newTestClient(plug.host()).Electricity(t.Context())
	if err != nil {
		t.Fatalf("Electricity: %v", err)
	}
	want := Reading{PowerW: 1205, VoltageV: 231.2, CurrentA: 5.23}
	if !near(r.PowerW, want.PowerW) || !near(r.VoltageV, want.VoltageV) || !near(r.CurrentA, want.CurrentA) {
		t.Errorf("Electricity = %+v, want %+v", r, want)
	}
}

func near(a, b float64) bool {
	d := a - b
	return d < 1e-9 && d > -1e-9
}

func TestSetOnSendsToggleX(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(strconv.FormatBool(on), func(t *testing.T) {
			plug := newFakePlug(t, func(req fakeRequest) (int, string) {
				return 200, ack("SETACK", req.Header.Namespace, `{}`)
			})
			if err := newTestClient(plug.host()).SetOn(t.Context(), on); err != nil {
				t.Fatalf("SetOn: %v", err)
			}
			reqs := plug.requests()
			if len(reqs) != 1 {
				t.Fatalf("got %d requests, want 1", len(reqs))
			}
			h := reqs[0].Header
			if h.Method != "SET" || h.Namespace != "Appliance.Control.ToggleX" {
				t.Errorf("got %s %s, want SET Appliance.Control.ToggleX", h.Method, h.Namespace)
			}
			onoff := 0
			if on {
				onoff = 1
			}
			var p struct {
				ToggleX struct {
					Channel *int `json:"channel"`
					OnOff   *int `json:"onoff"`
				} `json:"togglex"`
			}
			if err := json.Unmarshal(reqs[0].Payload, &p); err != nil {
				t.Fatalf("payload: %v", err)
			}
			if p.ToggleX.Channel == nil || *p.ToggleX.Channel != 0 || p.ToggleX.OnOff == nil || *p.ToggleX.OnOff != onoff {
				t.Errorf("payload = %s, want togglex channel 0 onoff %d", reqs[0].Payload, onoff)
			}
		})
	}
}

func TestDefaultMessageIDAndClock(t *testing.T) {
	plug := newFakePlug(t, func(req fakeRequest) (int, string) {
		return 200, ack("GETACK", req.Header.Namespace, `{"all":{"digest":{"togglex":[{"onoff":1}]}}}`)
	})
	c := New(plug.host(), testKey, 2*time.Second)
	before := time.Now().Unix()
	for range 2 {
		if _, err := c.State(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	after := time.Now().Unix()
	reqs := plug.requests()
	hexID := regexp.MustCompile(`^[0-9a-f]{32}$`)
	for _, r := range reqs {
		if !hexID.MatchString(r.Header.MessageID) {
			t.Errorf("messageId %q is not 32 lowercase hex chars", r.Header.MessageID)
		}
		if r.Header.Timestamp < before || r.Header.Timestamp > after {
			t.Errorf("timestamp %d outside [%d, %d]", r.Header.Timestamp, before, after)
		}
	}
	if reqs[0].Header.MessageID == reqs[1].Header.MessageID {
		t.Error("two requests share the same messageId")
	}
}

func TestWrongKeyIsRejectedByFake(t *testing.T) {
	plug := newFakePlug(t, func(req fakeRequest) (int, string) {
		return 200, ack("GETACK", req.Header.Namespace, `{"all":{"digest":{"togglex":[{"onoff":1}]}}}`)
	})
	c := New(plug.host(), "another-key", 2*time.Second)
	if _, err := c.State(t.Context()); err == nil {
		t.Fatal("a request signed with the wrong key must fail")
	}
}

// errorCases returns every failing scenario; each runs one client call against a fake plug.
func errorCases() []struct {
	name    string
	timeout time.Duration
	reply   func(req fakeRequest) (int, string)
	call    func(ctx context.Context, c *Client) error
} {
	state := func(ctx context.Context, c *Client) error { _, err := c.State(ctx); return err }
	electricity := func(ctx context.Context, c *Client) error { _, err := c.Electricity(ctx); return err }
	setOn := func(ctx context.Context, c *Client) error { return c.SetOn(ctx, true) }
	fixed := func(status int, body string) func(fakeRequest) (int, string) {
		return func(fakeRequest) (int, string) { return status, body }
	}
	return []struct {
		name    string
		timeout time.Duration
		reply   func(req fakeRequest) (int, string)
		call    func(ctx context.Context, c *Client) error
	}{
		{"error reply", 0, fixed(200, ack("ERROR", "Appliance.System.All", `{"error":{"code":5001,"detail":"sign error"}}`)), state},
		{"GETACK for a SET", 0, fixed(200, ack("GETACK", "Appliance.Control.ToggleX", `{}`)), setOn},
		{"SETACK for a GET", 0, fixed(200, ack("SETACK", "Appliance.System.All", `{}`)), state},
		{"bad JSON", 0, fixed(200, `{"header": nope`), state},
		{"empty body", 0, fixed(200, ``), electricity},
		{"HTTP 500", 0, fixed(500, `internal error`), state},
		{"HTTP 500 on SET", 0, fixed(500, ``), setOn},
		{"no togglex", 0, fixed(200, ack("GETACK", "Appliance.System.All", `{"all":{"digest":{}}}`)), state},
		{"togglex without onoff", 0, fixed(200, ack("GETACK", "Appliance.System.All", `{"all":{"digest":{"togglex":[{"channel":0}]}}}`)), state},
		{"onoff out of range", 0, fixed(200, ack("GETACK", "Appliance.System.All", `{"all":{"digest":{"togglex":[{"onoff":7}]}}}`)), state},
		{"no electricity", 0, fixed(200, ack("GETACK", "Appliance.Control.Electricity", `{}`)), electricity},
		{"electricity without power", 0, fixed(200, ack("GETACK", "Appliance.Control.Electricity", `{"electricity":{"voltage":2300,"current":0}}`)), electricity},
		{"payload wrong type", 0, fixed(200, ack("GETACK", "Appliance.Control.Electricity", `{"electricity":{"power":"high","voltage":2300,"current":0}}`)), electricity},
		{"timeout", 50 * time.Millisecond, func(fakeRequest) (int, string) {
			time.Sleep(300 * time.Millisecond)
			return 200, ack("GETACK", "Appliance.System.All", `{"all":{"digest":{"togglex":[{"onoff":1}]}}}`)
		}, state},
	}
}

func TestErrorsNeverContainTheKey(t *testing.T) {
	for _, tc := range errorCases() {
		t.Run(tc.name, func(t *testing.T) {
			plug := newFakePlug(t, tc.reply)
			timeout := 2 * time.Second
			if tc.timeout > 0 {
				timeout = tc.timeout
			}
			c := New(plug.host(), testKey, timeout)
			err := tc.call(t.Context(), c)
			if err == nil {
				t.Fatal("want error")
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("error leaks the key: %v", err)
			}
			if !strings.HasPrefix(err.Error(), "meross ") {
				t.Errorf("error %q should start with the package and namespace", err)
			}
		})
	}
}

func TestTimeoutIsPerRequest(t *testing.T) {
	plug := newFakePlug(t, func(req fakeRequest) (int, string) {
		time.Sleep(300 * time.Millisecond)
		return 200, ack("GETACK", req.Header.Namespace, `{"all":{"digest":{"togglex":[{"onoff":1}]}}}`)
	})
	c := New(plug.host(), testKey, 50*time.Millisecond)
	_, err := c.State(t.Context())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the per-request deadline", err)
	}
}

func TestCanceledContext(t *testing.T) {
	plug := newFakePlug(t, func(req fakeRequest) (int, string) {
		return 200, ack("GETACK", req.Header.Namespace, `{"all":{"digest":{"togglex":[{"onoff":1}]}}}`)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := newTestClient(plug.host()).State(ctx); err == nil {
		t.Fatal("want error on a canceled context")
	}
}

func TestClientFormattingHidesKey(t *testing.T) {
	c := New("plug.local", testKey, time.Second)
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if s := fmt.Sprintf(format, c); strings.Contains(s, testKey) {
			t.Errorf("fmt %s leaks the key: %s", format, s)
		}
	}
	if s := fmt.Sprintf("%+v", *c); strings.Contains(s, testKey) {
		t.Errorf("fmt %%+v of the struct value leaks the key: %s", s)
	}
}

func TestClientDoesNotUseProxy(t *testing.T) {
	c := New("plug.local", testKey, time.Second)
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T, want *http.Transport", c.http.Transport)
	}
	if tr.Proxy != nil {
		t.Error("the plug is on the local network: requests must not go through a proxy")
	}
}

func TestClientImplementsInterfaces(t *testing.T) {
	var c any = New("plug.local", testKey, time.Second)
	if _, ok := c.(Reader); !ok {
		t.Error("*Client does not implement Reader")
	}
	if _, ok := c.(Switcher); !ok {
		t.Error("*Client does not implement Switcher")
	}
}
