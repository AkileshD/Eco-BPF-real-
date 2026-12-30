package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Client reads EcoBPF's /api/v1. It never changes anything on the agent.
// The zero HTTP field means http.DefaultClient.
type Client struct {
	BaseURL string // e.g. http://127.0.0.1:7070
	HTTP    *http.Client
}

// NewClient returns a Client for baseURL with a 5 s request timeout.
func NewClient(baseURL string) *Client {
	return &Client{BaseURL: baseURL, HTTP: &http.Client{Timeout: 5 * time.Second}}
}

// Query selects a window and filters. Zero values mean the server defaults
// (DefaultWindow, all processes, DefaultN rows).
type Query struct {
	Window   time.Duration
	From, To time.Time // a time in the past, instead of Window
	PID      uint32
	Comm     string
	Service  string
	N        int // ignored by /flame

	BySite bool // only for /requests: one row for each host

	Method, Host, Path string // only for /xray: the page; "" = all

	Points int // only for /functions and /flame: with curves of at most this many points

	// Only for /functions:
	ByProgram bool     // one row for all processes of a program
	Functions []string // full names; none = all
}

func (q Query) values() url.Values {
	v := url.Values{}
	if q.Window > 0 {
		v.Set("window", q.Window.String())
	}
	if !q.To.IsZero() {
		v.Set("from", q.From.Format(time.RFC3339Nano))
		v.Set("to", q.To.Format(time.RFC3339Nano))
	}
	if q.PID != 0 {
		v.Set("pid", strconv.FormatUint(uint64(q.PID), 10))
	}
	if q.Comm != "" {
		v.Set("comm", q.Comm)
	}
	if q.Service != "" {
		v.Set("service", q.Service)
	}
	if q.N > 0 {
		v.Set("n", strconv.Itoa(q.N))
	}
	if q.BySite {
		v.Set("by", "site")
	}
	if q.ByProgram {
		v.Set("by", "program")
	}
	for k, value := range map[string]string{"method": q.Method, "host": q.Host, "path": q.Path} {
		if value != "" {
			v.Set(k, value)
		}
	}
	for _, name := range q.Functions {
		v.Add("function", name)
	}
	if q.Points > 0 {
		v.Set("points", strconv.Itoa(q.Points))
	}
	return v
}

// Intervals returns the intervals with seq > since (0 = all held), oldest first.
func (c *Client) Intervals(ctx context.Context, since uint64) (IntervalsResponse, error) {
	var r IntervalsResponse
	v := url.Values{}
	if since > 0 {
		v.Set("since", strconv.FormatUint(since, 10))
	}
	return r, c.get(ctx, PathIntervals, v, &r)
}

// Functions returns joules per function summed over a window.
func (c *Client) Functions(ctx context.Context, q Query) (FunctionsResponse, error) {
	var r FunctionsResponse
	return r, c.get(ctx, PathFunctions, q.values(), &r)
}

// Processes returns joules per process summed over a window.
func (c *Client) Processes(ctx context.Context, q Query) (ProcessesResponse, error) {
	var r ProcessesResponse
	return r, c.get(ctx, PathProcesses, q.values(), &r)
}

// Flame returns folded stacks with joules summed over a window.
func (c *Client) Flame(ctx context.Context, q Query) (FlameResponse, error) {
	var r FlameResponse
	q.N = 0
	return r, c.get(ctx, PathFlame, q.values(), &r)
}

// Endpoints returns joules per request handler summed over a window.
func (c *Client) Endpoints(ctx context.Context, q Query) (EndpointsResponse, error) {
	var r EndpointsResponse
	return r, c.get(ctx, PathEndpoints, q.values(), &r)
}

// Services returns joules per container, pod and systemd service summed over a window.
func (c *Client) Services(ctx context.Context, q Query) (ServicesResponse, error) {
	var r ServicesResponse
	return r, c.get(ctx, PathServices, q.values(), &r)
}

// Requests returns joules per page of every Go web server summed over a window.
func (c *Client) Requests(ctx context.Context, q Query) (RequestsResponse, error) {
	var r RequestsResponse
	return r, c.get(ctx, PathRequests, q.values(), &r)
}

// Xray returns when the requests for a page use their energy, summed over a window.
func (c *Client) Xray(ctx context.Context, q Query) (XrayResponse, error) {
	var r XrayResponse
	return r, c.get(ctx, PathXray, q.values(), &r)
}

// History returns the summaries of the minutes saved in a window (DefaultHistory if none
// is given) or between two times.
func (c *Client) History(ctx context.Context, q Query) (HistoryResponse, error) {
	var r HistoryResponse
	return r, c.get(ctx, PathHistory, q.values(), &r)
}

// Programs returns every program that ran in a window (DefaultHistory if none is given) or
// between two times, out of the saved history.
func (c *Client) Programs(ctx context.Context, q Query) (ProgramsResponse, error) {
	var r ProgramsResponse
	return r, c.get(ctx, PathPrograms, q.values(), &r)
}

// Health returns the agent's configuration and the newest interval's health.
func (c *Client) Health(ctx context.Context) (HealthResponse, error) {
	var r HealthResponse
	return r, c.get(ctx, PathHealth, nil, &r)
}

func (c *Client) get(ctx context.Context, path string, v url.Values, out any) error {
	u := c.BaseURL + path
	if len(v) > 0 {
		u += "?" + v.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e Error
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return fmt.Errorf("ecobpf api %s: %s: %s", path, resp.Status, e.Error)
		}
		return fmt.Errorf("ecobpf api %s: %s", path, resp.Status)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("ecobpf api %s: %w", path, err)
	}
	return nil
}
