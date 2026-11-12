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
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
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
		var env struct {
			Error model.Error `json:"error"`
		}
		if json.Unmarshal(raw, &env) != nil || env.Error.Code == "" {
			return &Error{Status: res.StatusCode, API: model.Error{Code: "http_" + strconv.Itoa(res.StatusCode), Message: strings.TrimSpace(string(raw))}}
		}
		return &Error{Status: res.StatusCode, API: env.Error}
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

// Watch streams SSE events to fn until ctx ends or fn returns an error.
func (c *Client) Watch(ctx context.Context, query url.Values, fn func(Event) error) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.BaseURL+"/v1/watch?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		raw, _ := io.ReadAll(res.Body)
		return fmt.Errorf("watch: %d %s", res.StatusCode, raw)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var e Event
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return sc.Err()
}
