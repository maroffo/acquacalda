// ABOUTME: Signed client for the Meross MSS210P local HTTP API: on/off state, power reading, switching
// ABOUTME: Read-only callers depend on Reader; only code that may switch the plug gets a Switcher

package meross

import (
	"bytes"
	"context"
	"crypto/md5" // the device protocol mandates MD5 for the request signature
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	nsSystemAll   = "Appliance.System.All"
	nsElectricity = "Appliance.Control.Electricity"
	nsToggleX     = "Appliance.Control.ToggleX"

	maxReplyBytes = 1 << 20
)

// Reading is one electricity measurement from the plug.
type Reading struct {
	PowerW, VoltageV, CurrentA float64
}

// Reader reads the plug without changing it.
type Reader interface {
	State(ctx context.Context) (on bool, err error)
	Electricity(ctx context.Context) (Reading, error)
}

// Switcher turns the plug on or off.
type Switcher interface {
	SetOn(ctx context.Context, on bool) error
}

var (
	_ Reader   = (*Client)(nil)
	_ Switcher = (*Client)(nil)
)

// Client talks to one plug. It is safe for concurrent use.
type Client struct {
	host         string
	key          string
	timeout      time.Duration
	http         *http.Client
	now          func() time.Time
	newMessageID func() string
}

// Option customizes a Client.
type Option func(*Client)

// WithClock sets the clock used for request timestamps.
func WithClock(now func() time.Time) Option {
	return func(c *Client) { c.now = now }
}

// WithMessageIDs sets the generator of request message ids.
func WithMessageIDs(next func() string) Option {
	return func(c *Client) { c.newMessageID = next }
}

// New returns a client for the plug at host (name or address, optionally with a port).
// Every request gives up after timeout.
func New(host, key string, timeout time.Duration, opts ...Option) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // the plug is on the local network
	c := &Client{
		host:         host,
		key:          key,
		timeout:      timeout,
		http:         &http.Client{Transport: transport},
		now:          time.Now,
		newMessageID: randomMessageID,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// String describes the client without the key.
func (c Client) String() string {
	return fmt.Sprintf("meross.Client{host: %q}", c.host)
}

// GoString describes the client without the key.
func (c Client) GoString() string {
	return c.String()
}

// State reports whether the plug relay is on.
func (c *Client) State(ctx context.Context) (bool, error) {
	var p struct {
		All struct {
			Digest struct {
				ToggleX []struct {
					OnOff *int `json:"onoff"`
				} `json:"togglex"`
			} `json:"digest"`
		} `json:"all"`
	}
	if err := c.call(ctx, "GET", nsSystemAll, nil, &p); err != nil {
		return false, err
	}
	t := p.All.Digest.ToggleX
	if len(t) == 0 || t[0].OnOff == nil {
		return false, fmt.Errorf("meross %s: reply has no togglex[0].onoff", nsSystemAll)
	}
	switch *t[0].OnOff {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, fmt.Errorf("meross %s: onoff is %d, want 0 or 1", nsSystemAll, *t[0].OnOff)
	}
}

// Electricity reads power, voltage and current, converted from mW, dV and mA to W, V and A.
func (c *Client) Electricity(ctx context.Context) (Reading, error) {
	var p struct {
		Electricity *struct {
			Power   *float64 `json:"power"`
			Voltage *float64 `json:"voltage"`
			Current *float64 `json:"current"`
		} `json:"electricity"`
	}
	if err := c.call(ctx, "GET", nsElectricity, nil, &p); err != nil {
		return Reading{}, err
	}
	e := p.Electricity
	if e == nil || e.Power == nil || e.Voltage == nil || e.Current == nil {
		return Reading{}, fmt.Errorf("meross %s: reply lacks electricity power, voltage or current", nsElectricity)
	}
	return Reading{
		PowerW:   *e.Power / 1000,
		VoltageV: *e.Voltage / 10,
		CurrentA: *e.Current / 1000,
	}, nil
}

// SetOn switches the plug relay on or off.
func (c *Client) SetOn(ctx context.Context, on bool) error {
	onoff := 0
	if on {
		onoff = 1
	}
	payload := map[string]any{"togglex": map[string]int{"channel": 0, "onoff": onoff}}
	return c.call(ctx, "SET", nsToggleX, payload, nil)
}

type requestHeader struct {
	MessageID      string `json:"messageId"`
	Method         string `json:"method"`
	From           string `json:"from"`
	Namespace      string `json:"namespace"`
	Timestamp      int64  `json:"timestamp"`
	Sign           string `json:"sign"`
	PayloadVersion int    `json:"payloadVersion"`
}

type request struct {
	Header  requestHeader `json:"header"`
	Payload any           `json:"payload"`
}

type reply struct {
	Header struct {
		Method string `json:"method"`
	} `json:"header"`
	Payload json.RawMessage `json:"payload"`
}

// call sends one signed request and decodes the reply payload into out (when out is not nil).
// Errors name the namespace and never include the key or the reply body.
func (c *Client) call(ctx context.Context, method, namespace string, payload, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	if payload == nil {
		payload = struct{}{}
	}
	msgID := c.newMessageID()
	ts := c.now().Unix()
	sum := md5.Sum([]byte(msgID + c.key + strconv.FormatInt(ts, 10)))
	url := "http://" + c.host + "/config"
	body, err := json.Marshal(request{
		Header: requestHeader{
			MessageID:      msgID,
			Method:         method,
			From:           url,
			Namespace:      namespace,
			Timestamp:      ts,
			Sign:           hex.EncodeToString(sum[:]),
			PayloadVersion: 1,
		},
		Payload: payload,
	})
	if err != nil {
		return fmt.Errorf("meross %s: encode request: %w", namespace, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("meross %s: build request: %w", namespace, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("meross %s: %w", namespace, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("meross %s: HTTP status %d", namespace, resp.StatusCode)
	}

	var r reply
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReplyBytes)).Decode(&r); err != nil {
		return fmt.Errorf("meross %s: decode reply: %w", namespace, err)
	}
	if want := method + "ACK"; r.Header.Method != want {
		return fmt.Errorf("meross %s: reply method %q, want %q%s", namespace, r.Header.Method, want, deviceErrorCode(r.Payload))
	}
	if out != nil {
		if err := json.Unmarshal(r.Payload, out); err != nil {
			return fmt.Errorf("meross %s: decode payload: %w", namespace, err)
		}
	}
	return nil
}

// deviceErrorCode extracts payload.error.code from an ERROR reply, as " (device error N)".
func deviceErrorCode(payload json.RawMessage) string {
	var p struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Error == nil {
		return ""
	}
	return fmt.Sprintf(" (device error %d)", p.Error.Code)
}

// randomMessageID returns 16 random bytes as 32 hex characters.
func randomMessageID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error and always fills b
	return hex.EncodeToString(b)
}
