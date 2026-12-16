package api

// OpenAPI generation. The document is built from the route table
// (routes.go) and the Go types the handlers already decode and encode, so it
// follows the wire format: a field added to a struct shows up in the spec,
// and openapi_test.go checks every documented operation's real requests and
// responses against it.
//
// Schema mapping follows encoding/json, not Go:
//   - named structs become components/schemas entries referenced by $ref;
//     objects disallow additional properties (input is strict);
//   - a field is required unless tagged omitempty/omitzero;
//   - a pointer without omitempty is nullable; with omitempty it is optional
//     but never null (responses omit empty values rather than send null);
//   - struct tags: `jsonschema:"..."` is the description (shared with the MCP
//     tool schemas), `enum:"a,b"` restricts the values.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

const (
	streamSSE = "sse"
	streamWS  = "ws"
)

// --- document ---------------------------------------------------------------
//
// The subset of OpenAPI 3.1 the generator emits. Maps marshal with sorted
// keys, which keeps the output (and the golden file) deterministic.

type document struct {
	OpenAPI    string              `json:"openapi"`
	Info       info                `json:"info"`
	Servers    []server            `json:"servers"`
	Tags       []tag               `json:"tags"`
	Security   []requirement       `json:"security"`
	Paths      map[string]pathItem `json:"paths"`
	Components components          `json:"components"`
}

type info struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description"`
}

type server struct {
	URL string `json:"url"`
}

type tag struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// requirement names security schemes that together satisfy an operation.
type requirement map[string][]string

// pathItem maps a lower-case method to its operation.
type pathItem map[string]*operation

type operation struct {
	OperationID string              `json:"operationId"`
	Summary     string              `json:"summary"`
	Description string              `json:"description,omitempty"`
	Tags        []string            `json:"tags,omitempty"`
	Parameters  []parameter         `json:"parameters,omitempty"`
	RequestBody *requestBody        `json:"requestBody,omitempty"`
	Responses   map[string]response `json:"responses"`
	Security    *[]requirement      `json:"security,omitempty"` // &[]requirement{} = public
	Scope       string              `json:"x-required-scope,omitempty"`
}

type parameter struct {
	Ref         string  `json:"$ref,omitempty"`
	Name        string  `json:"name,omitempty"`
	In          string  `json:"in,omitempty"`
	Required    bool    `json:"required,omitempty"`
	Description string  `json:"description,omitempty"`
	Schema      *schema `json:"schema,omitempty"`
}

type requestBody struct {
	Required bool                 `json:"required"`
	Content  map[string]mediaType `json:"content"`
}

type response struct {
	Ref         string               `json:"$ref,omitempty"`
	Description string               `json:"description,omitempty"`
	Headers     map[string]header    `json:"headers,omitempty"`
	Content     map[string]mediaType `json:"content,omitempty"`
	// WebSocket: the schema of each JSON text frame the server sends.
	MessageSchema *schema `json:"x-message-schema,omitempty"`
}

type header struct {
	Description string  `json:"description"`
	Schema      *schema `json:"schema"`
}

type mediaType struct {
	Schema      *schema `json:"schema"`
	EventSchema *schema `json:"x-event-schema,omitempty"` // SSE: the data: payload
	ItemSchema  *schema `json:"x-item-schema,omitempty"`  // JSON lines: each line
}

type components struct {
	Schemas         map[string]*schema        `json:"schemas"`
	Responses       map[string]response       `json:"responses"`
	Parameters      map[string]parameter      `json:"parameters"`
	SecuritySchemes map[string]securityScheme `json:"securitySchemes"`
}

type securityScheme struct {
	Type        string `json:"type"`
	Scheme      string `json:"scheme,omitempty"`
	In          string `json:"in,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description"`
}

// schema is the subset of JSON Schema 2020-12 the generator emits.
type schema struct {
	Ref                  string         `json:"$ref,omitempty"`
	Type                 any            `json:"type,omitempty"` // string, or []string with "null"
	Format               string         `json:"format,omitempty"`
	Description          string         `json:"description,omitempty"`
	Enum                 []any          `json:"enum,omitempty"`
	Minimum              *float64       `json:"minimum,omitempty"`
	Items                *schema        `json:"items,omitempty"`
	Properties           properties     `json:"properties,omitempty"`
	Required             []string       `json:"required,omitempty"`
	AdditionalProperties any            `json:"additionalProperties,omitempty"` // false or *schema
	OneOf                []*schema      `json:"oneOf,omitempty"`
	Discriminator        *discriminator `json:"discriminator,omitempty"`
}

type discriminator struct {
	PropertyName string            `json:"propertyName"`
	Mapping      map[string]string `json:"mapping"`
}

// properties keeps struct field order, so generated clients list fields the
// way the Go type declares them. It is the only ordered object in the spec.
type properties []property

type property struct {
	name   string
	schema *schema
}

func (ps properties) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range ps {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(p.name)
		v, err := json.Marshal(p.schema)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func jsonBody(s *schema) map[string]mediaType {
	return map[string]mediaType{"application/json": {Schema: s}}
}

// --- building the document ----------------------------------------------------

// OpenAPI returns the API's OpenAPI 3.1 document, generated from the route
// table and the handlers' Go types.
func OpenAPI() []byte { return openapiDoc() }

var openapiDoc = sync.OnceValue(func() []byte {
	b, err := json.MarshalIndent(buildDocument((&Server{}).routes()), "", "  ")
	if err != nil {
		panic(err)
	}
	return b
})

func (s *Server) serveOpenAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(OpenAPI())
}

const specDescription = "Headless ticketing for teams of agents.\n\n" +
	"Authenticate with `Authorization: Bearer cutie_...`. The web UI uses the `cutie_session` cookie (a server-side session id) " +
	"from POST /v1/session; cookie-authenticated writes must be same-origin. MCP " +
	"(streamable HTTP, bearer only) is served at /mcp and is not described here; an " +
	"`X-Cutie-Project: <prefix>` header on its initialize request gives the session a default " +
	"project for creates, claim_next and query_tickets.\n\n" +
	"A local board (`qt init`) is served on a Unix socket next to its `.cutie/db`: no token, admin " +
	"scope, and the `X-Cutie-As` header names the actor. Only that socket reads `X-Cutie-As`.\n\n" +
	"Responses are terse: empty values are omitted, never sent as null, and ticket " +
	"reads return a small default field set unless `fields=` asks for more. " +
	"Request bodies are strict: unknown fields are rejected, and so are unknown query parameters, " +
	"except on GET /v1/oauth/authorize, which ignores them as OAuth requires (RFC 6749 §3.1).\n\n" +
	"Errors are `{\"error\":{\"code\",\"message\",\"hint\"}}`; codes include invalid, not_found, " +
	"version_conflict, cycle, lease_held, in_use, unknown_label, too_broad, forbidden, " +
	"unauthorized, unavailable and cursor_reset."

// errorEnvelope is every error response.
type errorEnvelope struct {
	Error model.Error `json:"error"`
}

func buildDocument(routes []route) *document {
	g := newGen()
	doc := &document{
		OpenAPI: "3.1.0",
		Info:    info{Title: "cutie", Version: "1", Description: specDescription},
		Servers: []server{{URL: "/"}},
		Tags: []tag{
			{"session", "Identity and browser sessions"},
			{"tickets", "Tickets, claims, leases and plans"},
			{"attachments", "Files on tickets: upload, download, signed URLs"},
			{"sync", "Board snapshot and change streams"},
			{"workspace", "Statuses, labels and settings"},
			{"access", "People invited to sign in, browser sessions and CI trust policies (admin)"},
			{"tokens", "API tokens: yours, or everyone's as admin"},
		},
		Security: []requirement{{"bearer": {}}, {"session": {}}},
		Paths:    map[string]pathItem{},
	}
	seen := map[string]bool{}
	for i := range routes {
		rt := &routes[i]
		if seen[rt.ID] {
			panic(fmt.Sprintf("openapi: duplicate operation id %q", rt.ID))
		}
		seen[rt.ID] = true
		if doc.Paths[rt.Path] == nil {
			doc.Paths[rt.Path] = pathItem{}
		}
		doc.Paths[rt.Path][strings.ToLower(rt.Method)] = g.operation(rt)
	}
	doc.Components = components{
		Responses: map[string]response{
			"Error": {
				Description: "Error; the code says what went wrong and the hint how to fix it",
				Content:     jsonBody(g.of(reflect.TypeFor[errorEnvelope]())),
			},
		},
		Parameters: map[string]parameter{
			"IdempotencyKey": {
				Name: "Idempotency-Key", In: "header", Schema: &schema{Type: "string"},
				Description: "Retrying with the same key (same method and path) replays the stored response instead of applying the write twice",
			},
			"IfMatch": {
				Name: "If-Match", In: "header", Schema: &schema{Type: "string"},
				Description: "Ticket version for compare-and-set (the ETag of a read); equivalent to if_version in the body. A mismatch is version_conflict with the current state",
			},
		},
		SecuritySchemes: map[string]securityScheme{
			"bearer":  {Type: "http", Scheme: "bearer", Description: "API token cutie_..."},
			"session": {Type: "apiKey", In: "cookie", Name: SessionCookie, Description: "Web UI session from POST /v1/session"},
		},
		Schemas: g.schemas,
	}
	return doc
}

var pathParam = regexp.MustCompile(`\{(\w+)\}`)

func (g *gen) operation(rt *route) *operation {
	op := &operation{OperationID: rt.ID, Summary: rt.Summary, Description: rt.Desc}
	if rt.Tag != "" {
		op.Tags = []string{rt.Tag}
	}
	if rt.Public {
		op.Security = &[]requirement{}
	} else {
		op.Scope = rt.scope().String()
		if op.Description != "" {
			op.Description += "\n\n"
		}
		op.Description += "Requires `" + op.Scope + "` scope."
	}

	for _, m := range pathParam.FindAllStringSubmatch(rt.Path, -1) {
		desc := "Ticket id, e.g. AUTH-12 (the prefix may be omitted when the workspace has one project)"
		switch {
		case m[1] == "prefix":
			desc = "Project prefix, e.g. AUTH (case-insensitive)"
		case m[1] == "comment":
			desc = "Comment id, from the ticket's comments"
		case m[1] == "attachment":
			desc = "Attachment id, from the ticket's attachments (fields=attachments)"
		case m[1] == "token":
			desc = "The signed token, as issued in the URL"
		case m[1] == "code":
			desc = "The user code qt auth login shows, e.g. BCDF-GHJK (case, dashes and spaces don't matter)"
		case strings.HasPrefix(rt.Path, "/v1/tokens"):
			desc = "Token id from GET /v1/tokens"
		case strings.HasPrefix(rt.Path, "/v1/sessions"):
			desc = "Session id from GET /v1/sessions"
		case strings.HasPrefix(rt.Path, "/v1/identities"):
			desc = "Identity id from GET /v1/identities"
		}
		op.Parameters = append(op.Parameters, parameter{Name: m[1], In: "path", Required: true, Description: desc, Schema: &schema{Type: "string"}})
	}
	for _, f := range rt.queryFields() {
		s := g.of(f.Type)
		if e := f.Tag.Get("enum"); e != "" {
			s.Enum = enumValues(e, s)
		}
		op.Parameters = append(op.Parameters, parameter{Name: f.Tag.Get("query"), In: "query", Description: f.Tag.Get("jsonschema"), Schema: s})
	}
	if rt.Stream == streamSSE {
		op.Parameters = append(op.Parameters, parameter{Name: "Last-Event-ID", In: "header", Description: "Resume after this cursor (browsers send it on reconnect); same as since", Schema: &schema{Type: "string"}})
	}
	if rt.IfMatch {
		op.Parameters = append(op.Parameters, parameter{Ref: "#/components/parameters/IfMatch"})
	}
	if rt.Idempotent {
		op.Parameters = append(op.Parameters, parameter{Ref: "#/components/parameters/IdempotencyKey"})
	}

	if rt.Body != nil {
		in := g.of(reflect.TypeOf(rt.Body))
		op.RequestBody = &requestBody{Required: g.hasRequired(in), Content: jsonBody(in)}
	}
	if rt.RawBody {
		op.RequestBody = &requestBody{Required: true, Content: map[string]mediaType{
			"application/octet-stream": {Schema: &schema{Type: "string", Format: "binary"}},
		}}
	}

	ok := response{Description: http.StatusText(rt.status())}
	switch {
	case rt.Stream == streamSSE:
		ok.Description = "text/event-stream of committed events: `id: <cursor>`, `event: <type>`, `data: <Event JSON>`; comment lines carry the starting cursor and keepalives"
		ok.Content = map[string]mediaType{"text/event-stream": {
			Schema:      &schema{Type: "string"},
			EventSchema: g.of(reflect.TypeFor[model.Event]()),
		}}
	case rt.Stream == streamWS:
		ok.Description = "WebSocket upgrade. Frames are JSON text: {type:hello,cursor}, {type:events,events:[Event]}, {type:reset}. Close 4401 = token revoked, 4410 = cursor reset (reload)."
		ok.MessageSchema = g.of(reflect.TypeFor[wsFrame]())
	case rt.Lines != nil:
		ok.Description = "JSON lines (one object per line, x-item-schema), or CSV with format=csv"
		ok.Content = map[string]mediaType{
			"application/x-ndjson": {Schema: &schema{Type: "string"}, ItemSchema: g.of(reflect.TypeOf(rt.Lines))},
			"text/csv":             {Schema: &schema{Type: "string"}},
		}
		ok.Headers = map[string]header{
			"Content-Disposition": {Description: "attachment; filename=...", Schema: &schema{Type: "string"}},
		}
	case rt.RawResp:
		ok.Description = "The file's bytes, with its stored Content-Type"
		ok.Content = map[string]mediaType{"application/octet-stream": {Schema: &schema{Type: "string", Format: "binary"}}}
		ok.Headers = map[string]header{
			"Content-Disposition": {Description: "attachment; filename=...", Schema: &schema{Type: "string"}},
			"ETag":                {Description: "the file's sha256", Schema: &schema{Type: "string"}},
		}
	case rt.Resp != nil:
		ok.Content = jsonBody(g.of(reflect.TypeOf(rt.Resp)))
		if rt.ETag || rt.Idempotent {
			ok.Headers = map[string]header{}
		}
		if rt.ETag {
			ok.Headers["ETag"] = header{Description: "ticket version, for If-Match", Schema: &schema{Type: "string"}}
		}
		if rt.Idempotent {
			ok.Headers["Idempotent-Replay"] = header{Description: "true when this is the stored response to a repeated Idempotency-Key", Schema: &schema{Type: "string", Enum: []any{"true"}}}
		}
	}
	op.Responses = map[string]response{
		strconv.Itoa(rt.status()): ok,
		"default":                 {Ref: "#/components/responses/Error"},
	}
	return op
}

// hasRequired reports whether a request body must be sent: only when its
// object has required properties.
func (g *gen) hasRequired(s *schema) bool {
	if s.Ref != "" {
		s = g.schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
	}
	return s != nil && len(s.Required) > 0
}

// --- reflection ---------------------------------------------------------------

type fieldKey struct {
	t    reflect.Type
	name string
}

type gen struct {
	schemas map[string]*schema
	owner   map[string]reflect.Type
	names   map[reflect.Type]string
	special map[reflect.Type]func() *schema
	fields  map[fieldKey]func() *schema
}

func newGen() *gen {
	g := &gen{
		schemas: map[string]*schema{},
		owner:   map[string]reflect.Type{},
		names: map[reflect.Type]string{
			reflect.TypeFor[engine.View]():      "Ticket",
			reflect.TypeFor[engine.LinkView]():  "Link",
			reflect.TypeFor[engine.LeaseView](): "Lease",
			reflect.TypeFor[model.Error]():      "ErrorBody",
		},
	}
	ttl := func() *schema {
		return &schema{
			Description: "lease length: seconds or a duration string (default 5m, max 1h); heartbeats renew by it",
			OneOf: []*schema{
				{Type: "number", Description: "seconds"},
				{Type: "string", Description: `Go duration, e.g. "10m"`},
			},
		}
	}
	// Types whose JSON form reflection cannot see (custom marshalers).
	g.special = map[reflect.Type]func() *schema{
		reflect.TypeFor[time.Time]():       func() *schema { return &schema{Type: "string", Format: "date-time"} },
		reflect.TypeFor[json.RawMessage](): func() *schema { return &schema{} },
		reflect.TypeFor[model.Category](): func() *schema {
			return &schema{Type: "string", Enum: []any{"todo", "active", "done", "cancelled"}}
		},
		reflect.TypeFor[engine.BatchOp](): g.batchOp,
	}
	// Fields whose Go type is looser than their JSON contract.
	g.fields = map[fieldKey]func() *schema{
		{reflect.TypeFor[claimReq](), "TTL"}:    ttl,
		{reflect.TypeFor[claimIDsReq](), "TTL"}: ttl,
		{reflect.TypeFor[engine.BatchResult](), "Results"}: func() *schema {
			return &schema{Type: "array", Description: "one result per op, in order", Items: &schema{OneOf: []*schema{
				g.of(reflect.TypeFor[engine.WriteResult]()),
				g.of(reflect.TypeFor[engine.CommentResult]()),
			}}}
		},
		{reflect.TypeFor[model.Event](), "Type"}: func() *schema {
			s := &schema{Type: "string"}
			for _, t := range model.EventTypes {
				s.Enum = append(s.Enum, t)
			}
			return s
		},
		{reflect.TypeFor[model.Event](), "Payload"}: func() *schema {
			return &schema{Type: "object", AdditionalProperties: &schema{}, Description: "event payload; ticket.updated carries only the changed fields plus version"}
		},
	}
	return g
}

// batchOp documents BatchOp's hand-written decoder: a union keyed by "op".
func (g *gen) batchOp() *schema {
	variants := []struct {
		ops []string
		t   reflect.Type
	}{
		{[]string{"create"}, reflect.TypeFor[engine.BatchCreateOp]()},
		{[]string{"update"}, reflect.TypeFor[engine.BatchUpdateOp]()},
		{[]string{"comment"}, reflect.TypeFor[engine.BatchCommentOp]()},
		{[]string{"complete", "release"}, reflect.TypeFor[engine.BatchIDOp]()},
		{[]string{"advance"}, reflect.TypeFor[engine.BatchAdvanceOp]()},
	}
	s := &schema{Discriminator: &discriminator{PropertyName: "op", Mapping: map[string]string{}}}
	for _, v := range variants {
		ref := g.of(v.t)
		s.OneOf = append(s.OneOf, ref)
		for _, o := range v.ops {
			s.Discriminator.Mapping[o] = ref.Ref
		}
	}
	return s
}

// of returns the schema for t, registering named structs as components.
func (g *gen) of(t reflect.Type) *schema {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if f := g.special[t]; f != nil {
		return f()
	}
	switch t.Kind() {
	case reflect.Struct:
		if t.Name() == "" {
			return g.object(t)
		}
		name := g.componentName(t)
		if _, ok := g.schemas[name]; !ok {
			g.schemas[name] = nil // reserve: recursive types terminate on the $ref
			g.schemas[name] = g.object(t)
		}
		return &schema{Ref: "#/components/schemas/" + name}
	case reflect.Slice, reflect.Array:
		return &schema{Type: "array", Items: g.of(t.Elem())}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			panic(fmt.Sprintf("openapi: map key %v is not a string", t.Key()))
		}
		return &schema{Type: "object", AdditionalProperties: g.of(t.Elem())}
	case reflect.String:
		return &schema{Type: "string"}
	case reflect.Bool:
		return &schema{Type: "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return &schema{Type: "integer"}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		zero := 0.0
		return &schema{Type: "integer", Minimum: &zero}
	case reflect.Float32, reflect.Float64:
		return &schema{Type: "number"}
	case reflect.Interface:
		return &schema{}
	}
	panic(fmt.Sprintf("openapi: unsupported type %v", t))
}

var reqSuffix = regexp.MustCompile(`(Req|Resp)$`)

// componentName is the schema name for t: an override from g.names, else the
// Go name exported, with Req/Resp spelled out.
func (g *gen) componentName(t reflect.Type) string {
	name, ok := g.names[t]
	if !ok {
		r := []rune(t.Name())
		r[0] = unicode.ToUpper(r[0])
		name = reqSuffix.ReplaceAllStringFunc(string(r), func(s string) string {
			if s == "Req" {
				return "Request"
			}
			return "Response"
		})
	}
	if prev, ok := g.owner[name]; ok && prev != t {
		panic(fmt.Sprintf("openapi: %v and %v both map to schema %q; add one to gen.names", prev, t, name))
	}
	g.owner[name] = t
	return name
}

func (g *gen) object(t reflect.Type) *schema {
	s := &schema{Type: "object", AdditionalProperties: false}
	var named [][]int // embedded fields with a JSON name: their fields are not promoted
	for _, f := range reflect.VisibleFields(t) {
		if promotedFrom(f.Index, named) {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if name == "" && ft.Kind() == reflect.Struct {
				continue // inlined: its promoted fields follow
			}
			named = append(named, f.Index)
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		optional := slices.ContainsFunc(strings.Split(opts, ","), func(o string) bool {
			return o == "omitempty" || o == "omitzero"
		})

		var fs *schema
		if custom := g.fields[fieldKey{declaringType(t, f.Index), f.Name}]; custom != nil {
			fs = custom()
		} else {
			fs = g.of(f.Type)
			if f.Type.Kind() == reflect.Pointer && !optional {
				fs = nullable(fs)
			}
		}
		if d := f.Tag.Get("jsonschema"); d != "" {
			fs.Description = d
		}
		if e := f.Tag.Get("enum"); e != "" {
			fs.Enum = enumValues(e, fs)
		}
		s.Properties = append(s.Properties, property{name, fs})
		if !optional {
			s.Required = append(s.Required, name)
		}
	}
	return s
}

// nullable widens s to also accept null.
func nullable(s *schema) *schema {
	if s.Ref != "" || s.OneOf != nil {
		return &schema{OneOf: []*schema{s, {Type: "null"}}}
	}
	if t, ok := s.Type.(string); ok {
		c := *s
		c.Type = []string{t, "null"}
		return &c
	}
	return s // untyped ("any") already admits null
}

// declaringType is the struct that declares the field at idx (for promoted
// fields, the embedded type rather than t).
func declaringType(t reflect.Type, idx []int) reflect.Type {
	for _, i := range idx[:len(idx)-1] {
		t = t.Field(i).Type
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
	}
	return t
}

func promotedFrom(idx []int, named [][]int) bool {
	for _, p := range named {
		if len(idx) > len(p) && slices.Equal(idx[:len(p)], p) {
			return true
		}
	}
	return false
}

// enumValues parses an enum tag, as integers when the schema is an integer.
// On a slice it constrains the items and returns nil.
func enumValues(tag string, s *schema) []any {
	target := s
	if s.Items != nil {
		target = s.Items
	}
	var out []any
	for _, v := range strings.Split(tag, ",") {
		if target.Type == "integer" {
			n, err := strconv.Atoi(v)
			if err != nil {
				panic(fmt.Sprintf("openapi: enum %q is not an integer", v))
			}
			out = append(out, n)
		} else {
			out = append(out, v)
		}
	}
	if s.Items != nil {
		s.Items.Enum = out
		return nil
	}
	return out
}
