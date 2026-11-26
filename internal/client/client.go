// Package client is a small Go client for the quick-ticket HTTP API.
// It deliberately does not import server packages, so the CLI builds
// without CGO.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
	// Header is sent with every request, the watch stream included (a
	// local board's X-QT-As, for one).
	Header http.Header
}

// New returns a client with a pooled, keep-alive transport.
func New(baseURL, token string) *Client {
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: 256,
		IdleConnTimeout:     90 * time.Second,
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Token: token, HTTP: &http.Client{Transport: tr}}
}

// NewUnix returns a client for a server on a Unix socket (a local board's
// daemon). When a dial fails and redial is set, it runs redial (start the
// daemon again) and dials once more: only a dial is retried, so a request
// is never sent twice.
func NewUnix(socket string, redial func() error) *Client {
	dial := func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := dial(ctx)
			if err != nil && redial != nil {
				if rerr := redial(); rerr != nil {
					return nil, rerr
				}
				return dial(ctx)
			}
			return c, err
		},
		MaxIdleConns:    16,
		IdleConnTimeout: 30 * time.Second,
	}
	return &Client{BaseURL: "http://qt", HTTP: &http.Client{Transport: tr}}
}

// setHeaders adds the token and the client's fixed headers.
func (c *Client) setHeaders(req *http.Request) {
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	for k, v := range c.Header {
		req.Header[k] = v
	}
}

// Error is an API error response.
type Error struct {
	Status int
	API    model.Error
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s: %s", e.API.Code, e.API.Message)
	if e.API.Hint != "" {
		s += " (" + e.API.Hint + ")"
	}
	return s
}

// Code returns the API error code ("" if err is not an API error).
func Code(err error) string {
	if e, ok := err.(*Error); ok {
		return e.API.Code
	}
	return ""
}

// apiError decodes an error response body ({"error":{...}}), falling back
// to http_<status> with the raw body as the message.
func apiError(status int, raw []byte) *Error {
	var env struct {
		Error model.Error `json:"error"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Error.Code == "" {
		return &Error{Status: status, API: model.Error{Code: "http_" + strconv.Itoa(status), Message: strings.TrimSpace(string(raw))}}
	}
	return &Error{Status: status, API: env.Error}
}

// Req is a request option.
type Req struct {
	Idem    string
	Headers map[string]string
}

// Do performs a request. in may be nil, a []byte/json.RawMessage (sent
// verbatim) or any JSON-able value. out may be nil, *json.RawMessage or a
// pointer to decode into.
func (c *Client) Do(ctx context.Context, method, path string, in, out any, opt ...Req) error {
	var body io.Reader
	switch v := in.(type) {
	case nil:
	case []byte:
		body = bytes.NewReader(v)
	case json.RawMessage:
		body = bytes.NewReader(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	c.setHeaders(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opt {
		if o.Idem != "" {
			req.Header.Set("Idempotency-Key", o.Idem)
		}
		for k, v := range o.Headers {
			req.Header.Set(k, v)
		}
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode >= 400 {
		return apiError(res.StatusCode, raw)
	}
	switch o := out.(type) {
	case nil:
		return nil
	case *json.RawMessage:
		*o = bytes.TrimSpace(raw)
		return nil
	default:
		return json.Unmarshal(raw, out)
	}
}

// Upload streams body (size bytes; -1 if unknown) to path with PUT and
// decodes the JSON response into out. contentType may be empty.
func (c *Client) Upload(ctx context.Context, path string, body io.Reader, size int64, contentType string, out any, opt ...Req) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	c.setHeaders(req)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, o := range opt {
		if o.Idem != "" {
			req.Header.Set("Idempotency-Key", o.Idem)
		}
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode >= 400 {
		return apiError(res.StatusCode, raw)
	}
	if p, ok := out.(*json.RawMessage); ok {
		*p = bytes.TrimSpace(raw)
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Download streams the body of GET path into w.
func (c *Client) Download(ctx context.Context, path string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	c.setHeaders(req)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return apiError(res.StatusCode, raw)
	}
	_, err = io.Copy(w, res.Body)
	return err
}

// --- typed helpers used by qt and qtload ----------------------------------

type Lease struct {
	Holder    string    `json:"holder"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Ticket struct {
	ID        string          `json:"id"`
	Title     string          `json:"title,omitempty"`
	Status    string          `json:"status,omitempty"`
	Category  string          `json:"category,omitempty"`
	Assignee  string          `json:"assignee,omitempty"`
	Priority  *int            `json:"priority,omitempty"`
	Labels    []string        `json:"labels,omitempty"`
	Ready     bool            `json:"ready,omitempty"`
	Version   uint64          `json:"version,omitempty"`
	Body      string          `json:"body,omitempty"`
	Parent    string          `json:"parent,omitempty"`
	DependsOn []string        `json:"depends_on,omitempty"`
	BlockedBy []string        `json:"blocked_by,omitempty"`
	Unblocks  []string        `json:"unblocks,omitempty"`
	Children  []string        `json:"children,omitempty"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	Lease     *Lease          `json:"lease,omitempty"`
}

type WriteResult struct {
	ID        string         `json:"id"`
	Version   uint64         `json:"version"`
	Changed   map[string]any `json:"changed,omitempty"`
	Unblocked []string       `json:"unblocked,omitempty"`
}

type ClaimRequest struct {
	Project  string   `json:"project,omitempty"`
	Status   string   `json:"status,omitempty"`
	Labels   []string `json:"labels,omitempty"`
	Assignee string   `json:"assignee,omitempty"`
	Parent   string   `json:"parent,omitempty"`
	TTL      string   `json:"ttl,omitempty"`
}

// ClaimIDsRequest leases exactly the named tickets (POST /v1/tickets/claim).
type ClaimIDsRequest struct {
	IDs []string `json:"ids"`
	TTL string   `json:"ttl,omitempty"`
}

// Claim returns nil when nothing is claimable.
func (c *Client) Claim(ctx context.Context, r ClaimRequest) (*Ticket, error) {
	var out struct {
		Ticket *Ticket `json:"ticket"`
	}
	err := c.Do(ctx, "POST", "/v1/claim", r, &out)
	return out.Ticket, err
}

func (c *Client) Complete(ctx context.Context, id string, idem string) (*WriteResult, error) {
	var out WriteResult
	return &out, c.Do(ctx, "POST", "/v1/tickets/"+id+"/complete", nil, &out, Req{Idem: idem})
}

func (c *Client) Advance(ctx context.Context, id string) (*WriteResult, error) {
	var out WriteResult
	return &out, c.Do(ctx, "POST", "/v1/tickets/"+id+"/advance", nil, &out)
}

func (c *Client) Create(ctx context.Context, in map[string]any) (*WriteResult, error) {
	var out WriteResult
	return &out, c.Do(ctx, "POST", "/v1/tickets", in, &out)
}

func (c *Client) Get(ctx context.Context, id, fields string) (*Ticket, error) {
	var out Ticket
	p := "/v1/tickets/" + id
	if fields != "" {
		p += "?fields=" + url.QueryEscape(fields)
	}
	return &out, c.Do(ctx, "GET", p, nil, &out)
}

type Page struct {
	Items      []Ticket `json:"items"`
	Total      uint64   `json:"total"`
	NextCursor string   `json:"next_cursor,omitempty"`
	Match      string   `json:"match,omitempty"`      // "any": some or all hits lack a word
	EveryWord  uint64   `json:"every_word,omitempty"` // with Match "any": the leading hits that have every word
}

func (c *Client) Query(ctx context.Context, v url.Values) (*Page, error) {
	var out Page
	return &out, c.Do(ctx, "GET", "/v1/tickets?"+v.Encode(), nil, &out)
}

// Event is a committed change.
type Event struct {
	Seq   uint64          `json:"seq"`
	TS    time.Time       `json:"ts"`
	Actor string          `json:"actor"`
	Type  string          `json:"type"`
	ID    string          `json:"id,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

type Changes struct {
	Events   []Event    `json:"events"`
	Cursor   uint64     `json:"cursor"`
	CursorTS *time.Time `json:"cursor_ts,omitempty"`
	More     bool       `json:"more,omitempty"`
}

// Changes long-polls for events after since (nil = just get the cursor).
func (c *Client) Changes(ctx context.Context, since *uint64, wait time.Duration, limit int) (*Changes, error) {
	return c.ChangesAt(ctx, since, time.Time{}, wait, limit)
}

// ChangesAt is Changes with the cursor_ts that came with since, so the
// server can detect that its history changed underneath the cursor (the
// call then fails with code cursor_reset).
func (c *Client) ChangesAt(ctx context.Context, since *uint64, sinceTS time.Time, wait time.Duration, limit int) (*Changes, error) {
	v := url.Values{}
	if since != nil {
		v.Set("since", strconv.FormatUint(*since, 10))
		if !sinceTS.IsZero() {
			v.Set("since_ts", sinceTS.UTC().Format(time.RFC3339Nano))
		}
	}
	if wait > 0 {
		v.Set("wait", wait.String())
	}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	var out Changes
	return &out, c.Do(ctx, "GET", "/v1/changes?"+v.Encode(), nil, &out)
}

// Watch streams SSE events to fn until ctx ends, the server closes the
// stream or fn returns an error. A refused request comes back as *Error
// (Code(err) == "cursor_reset" when since isn't in the server's history).
func (c *Client) Watch(ctx context.Context, query url.Values, fn func(Event) error) error {
	_, err := c.stream(ctx, query, func(uint64) {}, fn)
	return err
}

// stream is one SSE connection. at gets the stream position from the
// server's ": cursor N" and ": keepalive N" comments, which advance past
// events the filter dropped. connected reports a 200 response.
func (c *Client) stream(ctx context.Context, query url.Values, at func(uint64), fn func(Event) error) (connected bool, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.BaseURL+"/v1/watch?"+query.Encode(), nil)
	if err != nil {
		return false, err
	}
	c.setHeaders(req)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		raw, _ := io.ReadAll(res.Body)
		return false, apiError(res.StatusCode, raw)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, ": "); ok {
			if _, n, ok := strings.Cut(rest, " "); ok && (strings.HasPrefix(rest, "cursor ") || strings.HasPrefix(rest, "keepalive ")) {
				if v, err := strconv.ParseUint(n, 10, 64); err == nil {
					at(v)
				}
			}
			continue
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var e Event
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return true, err
		}
		if err := fn(e); err != nil {
			return true, err
		}
	}
	if ctx.Err() != nil {
		return true, nil
	}
	return true, sc.Err()
}

// Follow is Watch that survives drops: it tracks the stream position (the
// cursor the server starts from, each keepalive's, each event's seq) and
// reconnects from it after a closed stream, a network error or a 5xx,
// backing off from 250 ms to 5 s. Any other refusal ends it, cursor_reset
// included. It returns when ctx ends (err nil, or the last connection error
// if no connection ever succeeded) or fn fails (fn's error), with the
// cursor to resume from; known is false when there was no since and the
// server never answered.
func (c *Client) Follow(ctx context.Context, query url.Values, fn func(Event) error) (cursor uint64, known bool, err error) {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	if s := q.Get("since"); s != "" {
		if cursor, err = strconv.ParseUint(s, 10, 64); err != nil {
			return 0, false, fmt.Errorf("since must be a cursor number: %q", s)
		}
		known = true
	}
	const maxBackoff = 5 * time.Second
	backoff := 250 * time.Millisecond
	reached := false // some connection got a 200
	for {
		var fnErr error
		connected, err := c.stream(ctx, q, func(n uint64) {
			if !known || n > cursor {
				cursor, known = n, true
				q.Set("since", strconv.FormatUint(n, 10))
				q.Del("since_ts") // no timestamp for a bare position
			}
		}, func(e Event) error {
			cursor, known = e.Seq, true
			q.Set("since", strconv.FormatUint(e.Seq, 10))
			q.Set("since_ts", e.TS.UTC().Format(time.RFC3339Nano))
			fnErr = fn(e)
			return fnErr
		})
		reached = reached || connected
		var endErr error // what ctx ending now returns
		if !reached {
			endErr = err // an unreachable server isn't a quiet stream
		}
		switch {
		case fnErr != nil:
			return cursor, known, fnErr
		case ctx.Err() != nil:
			return cursor, known, endErr
		}
		if e, ok := err.(*Error); ok && e.Status < 500 {
			return cursor, known, err
		}
		if connected {
			backoff = 250 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return cursor, known, endErr
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, maxBackoff)
	}
}
