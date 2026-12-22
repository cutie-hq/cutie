package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

// route is one entry in the API table. The same table registers the
// handlers (Server.Handler), enforces each route's scope before the handler
// runs, and generates the OpenAPI document (openapi.go), so the published
// contract and the server cannot disagree about paths or permissions.
type route struct {
	Method, Path string
	Handler      func(w http.ResponseWriter, r *http.Request) error

	// Public: no authentication; bootstrap only (sign-in, signed URLs).
	// Pinned by TestOpenAPIScopes: widen that test on purpose before
	// adding a route here.
	Public bool
	// Scope is the minimum token scope. Zero means read: a forgotten scope
	// still demands a token, so it can never make a route public, but it
	// does admit read tokens, so a mutating route at read must be on
	// TestOpenAPIScopes' exemption list.
	Scope model.Scope
	// ScopeHint is the hint on the forbidden error for a token below Scope.
	ScopeHint string

	// Documentation.
	Tag, ID, Summary, Desc string
	Body                   any // request body type, as a zero value
	Resp                   any // response body type, as a zero value
	Query                  any // struct of `query:"name"` fields
	Status                 int // success status; zero means 200

	// LooseQuery: query parameters the route doesn't declare are ignored
	// rather than rejected (strictQuery). Only for a query that is someone
	// else's protocol: OAuth's authorization request must ignore unknown
	// parameters (RFC 6749 §3.1).
	LooseQuery bool

	Idempotent bool   // goes through Service.Write: honours Idempotency-Key
	IfMatch    bool   // accepts If-Match for compare-and-set
	ETag       bool   // response carries the ticket version as ETag
	Stream     string // streamSSE or streamWS
	// RawBody: the request body is the raw bytes of a file
	// (application/octet-stream), not JSON. RawResp: a successful response
	// is a file download.
	RawBody, RawResp bool
	// Lines: a successful response streams one of this type per line
	// (JSON lines), or CSV.
	Lines any
}

func (rt *route) pattern() string { return rt.Method + " " + rt.Path }

func (rt *route) scope() model.Scope { return max(rt.Scope, model.ScopeRead) }

// queryFields are the route's declared query parameters: the fields of
// Query with a `query` tag. The OpenAPI document lists them and
// strictQuery accepts only them, so the two cannot disagree (T-229).
func (rt *route) queryFields() []reflect.StructField {
	if rt.Query == nil {
		return nil
	}
	var fs []reflect.StructField
	for _, f := range reflect.VisibleFields(reflect.TypeOf(rt.Query)) {
		if f.Tag.Get("query") != "" {
			fs = append(fs, f)
		}
	}
	return fs
}

// queryNames is queryFields' names, sorted.
func (rt *route) queryNames() []string {
	var ns []string
	for _, f := range rt.queryFields() {
		ns = append(ns, f.Tag.Get("query"))
	}
	slices.Sort(ns)
	return ns
}

func (rt *route) status() int {
	if rt.Status == 0 {
		return http.StatusOK
	}
	return rt.Status
}

func (s *Server) routes() []route {
	return []route{
		// --- session --------------------------------------------------------
		{
			Method: "POST", Path: "/v1/session", Handler: s.createSession, Public: true,
			Tag: "session", ID: "createSession", Summary: "Sign in with a token",
			Desc: "Creates a server-side session and sets its id (never the token) as the HttpOnly `cutie_session` cookie the web UI uses. Revoking the token ends the session. Same-origin requests only.",
			Body: sessionReq{}, Resp: Me{},
		},
		{
			Method: "DELETE", Path: "/v1/session", Handler: s.deleteSession, Public: true,
			Tag: "session", ID: "deleteSession", Summary: "Sign out: end the session and clear its cookie",
			Status: http.StatusNoContent,
		},
		{
			Method: "GET", Path: "/v1/auth/methods", Handler: s.authMethods, Public: true,
			Tag: "session", ID: "getAuthMethods", Summary: "How a browser can sign in",
			Desc: "Token sign-in (POST /v1/session) always works. With `oidc`, the server also offers sign-in through an OpenID Connect provider: " +
				"send the browser to `GET /v1/auth/oidc/login?next=<path>` (a redirect, not a JSON call); it returns through `/v1/auth/oidc/callback` to `next`, " +
				"or to `/signin?error=not_invited|denied|failed`.",
			Resp: AuthMethods{},
		},
		// --- device sign-in (RFC 8628 shape): qt auth login ---------------
		{
			Method: "POST", Path: "/v1/auth/device", Handler: s.startDevice, Public: true,
			Tag: "session", ID: "startDeviceSignIn", Summary: "Start a device sign-in (the CLI's browser login)",
			Desc: "Show `user_code` and send the person to `verification_uri` (or open `verification_uri_complete`), where they approve it signed in; " +
				"then poll POST /v1/auth/device/token every `interval` seconds. The codes last `expires_in` seconds. " +
				"`not_found` when the server has no OIDC sign-in: log in with a token instead. " +
				"`unavailable` (503) when too many device sign-ins are in progress: try again in a few minutes.",
			Body: deviceStartReq{}, Resp: DeviceAuthorization{},
		},
		{
			Method: "POST", Path: "/v1/auth/device/token", Handler: s.deviceToken, Public: true,
			Tag: "session", ID: "pollDeviceSignIn", Summary: "Poll a device sign-in for its token",
			Desc: "Once approved, returns the new token, once: it acts as and is owned by the person who approved, is named `<device> <client>`, " +
				"replaces their earlier token with that name, and stops working after 90 days unused. " +
				"Until then the error code says why: `authorization_pending` (poll again), `slow_down` (add 5 s to the interval; `extra.interval` has the new one), " +
				"`access_denied` or `expired_token` (start again).",
			Body: deviceTokenReq{}, Resp: tokenCreated{},
		},
		{
			Method: "GET", Path: "/v1/auth/device/{code}", Handler: s.getDevice,
			Tag: "session", ID: "getDeviceSignIn", Summary: "A pending device sign-in, for the approval page",
			Desc: "The device, client, address and time it was asked from, so the person can tell it is theirs. `not_found` once expired or used.",
			Resp: control.DeviceInfo{},
		},
		{
			Method: "POST", Path: "/v1/auth/device/{code}/approve", Handler: s.approveDevice,
			Tag: "session", ID: "approveDeviceSignIn", Summary: "Approve a device sign-in",
			Desc: "Browser sessions only (same-origin), not bearer tokens, and signed in with SSO (OIDC), not with a token (`forbidden`), " +
				"unless the server allows insecure token minting (`qt serve --insecure-token-minting`). " +
				"The device's next poll gets a token of `scope`, as you.",
			Body:   deviceApproveReq{},
			Status: http.StatusNoContent,
		},
		{
			Method: "POST", Path: "/v1/auth/device/{code}/deny", Handler: s.denyDevice,
			Tag: "session", ID: "denyDeviceSignIn", Summary: "Deny a device sign-in",
			Desc:   "Browser sessions only (same-origin). The device's next poll is `access_denied`.",
			Status: http.StatusNoContent,
		},
		// --- MCP OAuth (T-117): the approve page's calls -------------------
		{
			Method: "GET", Path: "/v1/oauth/authorize", Handler: s.getAuthorize,
			Tag: "session", ID: "getOAuthRequest", Summary: "An MCP client's authorization request, for the approve page",
			Desc: "The query is the authorization request as the client sent it to /oauth/authorize (the authorization endpoint in " +
				"/.well-known/oauth-authorization-server). Returns who is asking and where approving sends the access. " +
				"`invalid` for a bad request; when the client should hear about it, `extra.redirect` is the way back to the client with the error: " +
				"offer it, never follow it unasked (anyone can register a redirect URI). " +
				"`not_found` when the server has neither OIDC sign-in nor insecure token minting: it offers no MCP OAuth then. " +
				"The OAuth protocol endpoints (protected resource and authorization server metadata, POST /v1/oauth/register, POST /v1/oauth/token) " +
				"speak OAuth's own wire format and are outside this document.",
			Query: authorizeQuery{}, LooseQuery: true, Resp: OAuthRequest{},
		},
		{
			Method: "POST", Path: "/v1/oauth/authorize", Handler: s.decideAuthorize,
			Tag: "session", ID: "decideOAuthRequest", Summary: "Approve or deny an MCP client's authorization request",
			Desc: "Browser sessions only (same-origin), not bearer tokens. To approve, " +
				"a browser signed in with SSO (OIDC), not with a token (`forbidden`), unless the server allows insecure token minting (`qt serve --insecure-token-minting`). " +
				"`not_found` when the server offers neither. Returns where to send the browser: back to the client with a code, " +
				"which it exchanges for a token of `access` owned by and acting as you (named `<client> (<redirect host>)`, lapsing after 90 days unused), " +
				"or with access_denied. Errors as for getOAuthRequest.",
			Body: OAuthDecision{}, Resp: OAuthRedirect{},
		},
		{
			Method: "GET", Path: "/v1/me", Handler: s.me,
			Tag: "session", ID: "getMe", Summary: "Who the token belongs to",
			Resp: Me{},
		},
		{
			Method: "GET", Path: "/v1/vocabulary", Handler: s.vocabulary,
			Tag: "session", ID: "getVocabulary", Summary: "Statuses, labels and settings in one read",
			Desc: "What an agent needs before writing: valid status names, labels in use (with counts) and workspace settings.",
			Resp: Vocabulary{},
		},

		// --- tickets --------------------------------------------------------
		{
			Method: "POST", Path: "/v1/claim", Handler: s.claim, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "claim", Summary: "Atomically claim the next ready ticket",
			Desc: "Leases the most urgent ready, unblocked, unleased ticket in a status queue (default: the workspace's ready status) and returns it with body, lease, parent and dependencies. `ticket` is null when there is no work. To lease specific tickets, use POST /v1/tickets/claim.",
			Body: claimReq{}, Resp: engine.ClaimResult{},
		},
		{
			Method: "POST", Path: "/v1/tickets/claim", Handler: s.claimIDs, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "claimTickets", Summary: "Claim the named tickets, all or none",
			Desc: "Leases every named ticket in one transaction, in whatever status it is in, and returns them (with body, lease, parent and dependencies) in the order named. " +
				"If any can't be claimed (not found, finished, leased, blocked, has open children), nothing is leased and `why` gives the reason for each that can't. At most 100 ids.",
			Body: claimIDsReq{}, Resp: engine.ClaimIDsResult{},
		},
		{
			Method: "POST", Path: "/v1/tickets", Handler: s.create, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "createTicket", Summary: "Create a ticket",
			Desc: "`ref` is only valid inside /v1/batch. Dependency cycles are rejected with the loop named.",
			Body: engine.CreateInput{}, Resp: engine.WriteResult{}, Status: http.StatusCreated,
		},
		{
			Method: "GET", Path: "/v1/tickets", Handler: s.query,
			Tag: "tickets", ID: "queryTickets", Summary: "Query tickets",
			Query: ticketQuery{}, Resp: engine.QueryResult{},
		},
		{
			Method: "GET", Path: "/v1/tickets/{id}", Handler: s.get, ETag: true,
			Tag: "tickets", ID: "getTicket", Summary: "Read a ticket",
			Desc:  "Default fields are title, status, assignee, priority, labels, ready and version.",
			Query: fieldsQuery{}, Resp: engine.View{},
		},
		{
			Method: "PATCH", Path: "/v1/tickets/{id}", Handler: s.update, Scope: model.ScopeWrite, Idempotent: true, IfMatch: true,
			Tag: "tickets", ID: "updateTicket", Summary: "Update a ticket",
			Desc: "Only the fields sent change. A status change releases the lease. Returns the changed fields (title, body and meta by name only, never echoed) and any tickets this unblocked.",
			Body: engine.UpdateInput{}, Resp: engine.WriteResult{},
		},
		{
			Method: "DELETE", Path: "/v1/tickets/{id}", Handler: s.deleteTicket, Scope: model.ScopeAdmin, Idempotent: true, IfMatch: true,
			ScopeHint: engine.CancelInsteadHint,
			Tag:       "tickets", ID: "deleteTicket", Summary: "Delete a ticket permanently",
			Desc: "**Permanent: cannot be undone.** Prefer cancelling unless the ticket was created by mistake. " +
				"`if_version` (or If-Match) is required. Refused with `lease_held` while another principal holds the lease, " +
				"and with `in_use` while the ticket has children or an open ticket depends on it. " +
				"Dependencies from done/cancelled tickets and links from any ticket are removed first (as `ticket.updated` events). " +
				"The event log keeps the ticket's history; its id is never reused.",
			Query: deleteQuery{}, Resp: engine.DeleteResult{},
		},
		{
			Method: "POST", Path: "/v1/tickets/{id}/heartbeat", Handler: s.heartbeat, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "heartbeat", Summary: "Extend your lease",
			Desc: "Renews the lease by its own length (the TTL it was claimed with) from now. Takes no body.",
			Resp: engine.LeaseResult{},
		},
		{
			Method: "POST", Path: "/v1/tickets/{id}/release", Handler: s.release, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "release", Summary: "Release your lease",
			Desc: "Gives up the lease without changing status. Takes no body.",
			Resp: engine.WriteResult{},
		},
		{
			Method: "POST", Path: "/v1/tickets/{id}/advance", Handler: s.advance, Scope: model.ScopeWrite, Idempotent: true, IfMatch: true,
			Tag: "tickets", ID: "advance", Summary: "Move to the next (or a named) status",
			Desc: "Hands the ticket to the next status queue in position order (e.g. impl → review), or to the status named in `to`, and releases the lease; with `hold` the caller, who must hold the lease, keeps it in the new status (the response carries it). Claiming never moves a ticket; advance is how a stage hands off.",
			Body: advanceReq{}, Resp: engine.WriteResult{},
		},
		{
			Method: "POST", Path: "/v1/tickets/{id}/complete", Handler: s.complete, Scope: model.ScopeWrite, Idempotent: true, IfMatch: true,
			Tag: "tickets", ID: "complete", Summary: "Mark done",
			Desc: "Moves the ticket to the first done status. `unblocked` lists tickets that became ready.",
			Body: transitionReq{}, Resp: engine.WriteResult{},
		},
		{
			Method: "GET", Path: "/v1/tickets/{id}/comments", Handler: s.listComments,
			Tag: "tickets", ID: "listComments", Summary: "List comments",
			Resp: commentsResp{},
		},
		{
			Method: "POST", Path: "/v1/tickets/{id}/comments", Handler: s.addComment, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "addComment", Summary: "Add a comment",
			Body: commentReq{}, Resp: engine.CommentResult{}, Status: http.StatusCreated,
		},
		{
			Method: "DELETE", Path: "/v1/tickets/{id}/comments/{comment}", Handler: s.deleteComment, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "deleteComment", Summary: "Delete a comment permanently",
			Desc: "**Permanent: cannot be undone.** A write token deletes its own comments (by principal); an admin deletes any. " +
				"Someone else's comment is `forbidden`. The event log keeps the original comment.added event.",
			Resp: engine.DeleteResult{},
		},
		{
			Method: "PUT", Path: "/v1/tickets/{id}/attachments", Handler: s.uploadAttachment, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "attachments", ID: "uploadAttachment", Summary: "Attach a file",
			Desc: "The body is the file's raw bytes (`curl -T file`), at most 100 MiB (`too_large` otherwise). Each call adds an attachment; send an Idempotency-Key to make retries safe. " +
				"The content type is the request's Content-Type, else guessed from the name's extension. List attachments with `fields=attachments` on the ticket.",
			Query: attachQuery{}, RawBody: true, Resp: engine.AttachResult{}, Status: http.StatusCreated,
		},
		{
			Method: "GET", Path: "/v1/tickets/{id}/attachments/{attachment}", Handler: s.downloadAttachment,
			Tag: "attachments", ID: "downloadAttachment", Summary: "Download an attachment",
			Desc:    "Always a download (`Content-Disposition: attachment`), with `X-Content-Type-Options: nosniff` and a sandboxing CSP. A JavaScript content type is sent as `text/plain`, so no browser runs it as a script. Range requests work on the filesystem blob store.",
			RawResp: true,
		},
		{
			Method: "DELETE", Path: "/v1/tickets/{id}/attachments/{attachment}", Handler: s.removeAttachment, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "attachments", ID: "removeAttachment", Summary: "Remove an attachment",
			Desc: "Any write token may remove any attachment. The event log keeps the attachment.added event.",
			Resp: engine.DeleteResult{},
		},
		{
			Method: "PUT", Path: "/v1/signed/{token}", Handler: s.signedUpload, Public: true,
			Tag: "attachments", ID: "signedUpload", Summary: "Upload a file with a signed URL",
			Desc: "The URL (from the MCP tool attach_file) is the authorisation: no token. It uploads one file to one ticket as the principal that asked for it, " +
				"for 10 minutes. It is single-use: a repeated PUT returns the first upload's result. Body and limits as for uploadAttachment.",
			RawBody: true, Resp: engine.AttachResult{}, Status: http.StatusCreated,
		},
		{
			Method: "GET", Path: "/v1/signed/{token}", Handler: s.signedDownload, Public: true,
			Tag: "attachments", ID: "signedDownload", Summary: "Download a file with a signed URL",
			Desc:    "The URL (from the MCP tool get_attachment) is the authorisation: no token. It works for 10 minutes. Response as for downloadAttachment.",
			RawResp: true,
		},
		{
			Method: "GET", Path: "/v1/tickets/{id}/history", Handler: s.history,
			Tag: "tickets", ID: "getHistory", Summary: "A ticket's events",
			Query: historyQuery{}, Resp: History{},
		},
		{
			Method: "POST", Path: "/v1/batch", Handler: s.batch, Scope: model.ScopeWrite, Idempotent: true,
			Tag: "tickets", ID: "batch", Summary: "Apply operations atomically",
			Desc: "All ops succeed or none do. A create's `ref` (e.g. `$a`) can be used as an id by later ops; `refs` maps them to real ids. A failing op's error carries `op_index`.",
			Body: batchReq{}, Resp: engine.BatchResult{},
		},
		{
			Method: "GET", Path: "/v1/plan/{id}", Handler: s.plan,
			Tag: "tickets", ID: "getPlan", Summary: "Execution plan under a ticket",
			Desc: "The open descendants of a ticket grouped into waves that can run in parallel, with the critical path and blockers outside the tree.",
			Resp: engine.Plan{},
		},
		{
			Method: "GET", Path: "/v1/export", Handler: s.export,
			Tag: "tickets", ID: "exportTickets", Summary: "Export tickets as JSON lines or CSV",
			Desc: "Every matching ticket in one streamed response, oldest first (whole workspace by default). " +
				"JSON lines (the default) are lossless: one ticket per line with every stored field, `category`, its comments and its attachments' metadata (not their bytes); " +
				"computed fields (ready, blocked_by, unblocks, children, lease, version) are left out, and parent, depends_on and links name tickets by id. " +
				"`format=csv` is one row per ticket for spreadsheets, without comments or attachments; a cell starting with = + - @ is prefixed with an apostrophe. Gzipped when accepted.",
			Query: exportQuery{}, Lines: engine.View{},
		},
		{
			Method: "GET", Path: "/v1/stats", Handler: s.stats,
			Tag: "tickets", ID: "getStats", Summary: "Workspace counts",
			Resp: engine.Stats{},
		},

		// --- sync -----------------------------------------------------------
		{
			Method: "GET", Path: "/v1/snapshot", Handler: s.snapshot,
			Tag: "sync", ID: "getSnapshot", Summary: "Full board (the web UI boots from it)",
			Desc: "Every ticket in a compact row form plus the vocabulary and `seq`, the cursor to follow with /v1/ws or /v1/changes. Gzipped when accepted.",
			Resp: snapshotResp{},
		},
		{
			Method: "GET", Path: "/v1/agents/passed", Handler: s.agentsPassed,
			Tag: "sync", ID: "getAgentsPassed", Summary: "Every agent identity's passed outcomes (the Agent View's scores)",
			Desc: "Each identity's live passed outcome comments as [ticket n, comment id] pairs, all-time, `ids` naming each ticket n, and `seq`, the event they are current at. " +
				"The Agent View fetches it when it opens and counts each desk's pairs on the tickets in view; apply comment.added, comment.deleted and ticket.deleted after `seq` to keep it current. Gzipped when accepted.",
			Resp: engine.AgentsPassed{},
		},
		{
			Method: "GET", Path: "/v1/changes", Handler: s.changes,
			Tag: "sync", ID: "getChanges", Summary: "Events after a cursor (long-poll)",
			Desc:  "Committed events after `since`. With `wait`, blocks until there is one. A cursor that does not match history (restore, rebuild) is cursor_reset (410): reload the snapshot.",
			Query: changesQuery{}, Resp: Changes{},
		},
		{
			Method: "GET", Path: "/v1/watch", Handler: s.watch, Stream: streamSSE,
			Tag: "sync", ID: "watch", Summary: "Server-Sent Events stream",
			Desc:  "Committed events as they happen. Without `since` only new events are sent. The stream ends if the credential is revoked.",
			Query: watchQuery{},
		},
		{
			Method: "GET", Path: "/v1/ws", Handler: s.ws, Stream: streamWS,
			Tag: "sync", ID: "websocket", Summary: "WebSocket event stream",
			Desc:  "The web UI's stream. Accepts the session cookie (same-origin).",
			Query: wsQuery{}, Status: http.StatusSwitchingProtocols,
		},

		// --- workspace ------------------------------------------------------
		{
			Method: "GET", Path: "/v1/projects", Handler: s.getProjects,
			Tag: "workspace", ID: "listProjects", Summary: "List projects",
			Desc: "Each project owns a ticket id prefix (AUTH in AUTH-12) and numbers its tickets independently. A new workspace has none until an admin creates one.",
			Resp: projectsResp{},
		},
		{
			Method: "POST", Path: "/v1/projects", Handler: s.createProject, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "workspace", ID: "createProject", Summary: "Create a project",
			Desc: "The prefix is a letter then letters or digits, at most 10, case-insensitive and unique. Creating a ticket needs a project; with several, a create must name one.",
			Body: engine.ProjectInput{}, Resp: engine.ProjectView{}, Status: http.StatusCreated,
		},
		{
			Method: "PATCH", Path: "/v1/projects/{prefix}", Handler: s.updateProject, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "workspace", ID: "updateProject", Summary: "Rename a project",
			Desc: "The name can always change. The prefix can change only while the project has issued no ticket ids: ids are never reused or renamed.",
			Body: engine.ProjectPatch{}, Resp: engine.ProjectView{},
		},
		{
			Method: "DELETE", Path: "/v1/projects/{prefix}", Handler: s.deleteProject, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "workspace", ID: "deleteProject", Summary: "Delete a project created by mistake",
			Desc:   "Only a project that has issued no ticket ids, and not the workspace's last, can be deleted (in_use otherwise). A project with history stays.",
			Status: http.StatusNoContent,
		},
		{
			Method: "GET", Path: "/v1/statuses", Handler: s.getStatuses,
			Tag: "workspace", ID: "listStatuses", Summary: "List statuses",
			Resp: statusesResp{},
		},
		{
			Method: "PUT", Path: "/v1/statuses", Handler: s.putStatuses, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "workspace", ID: "setStatuses", Summary: "Replace the status list",
			Desc: "Existing statuses match by id, else by name. Each category needs at least one status; a status in use cannot be removed.",
			Body: statusesReq{}, Resp: statusesResp{},
		},
		{
			Method: "GET", Path: "/v1/labels", Handler: s.getLabels,
			Tag: "workspace", ID: "listLabels", Summary: "List labels with counts",
			Desc:  "Patterns: an exact name (kind:bug), key:* for any value of a key (sprint:*), or a trailing * for a plain prefix (spr*). `in` keeps labels matching any pattern (absent: all); `not_in` then drops labels matching any, so it wins on overlap. No match is an empty list. Other parameters and empty patterns are invalid.",
			Query: labelsQuery{}, Resp: labelsResp{},
		},
		{
			Method: "POST", Path: "/v1/labels", Handler: s.postLabels, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "workspace", ID: "createLabels", Summary: "Create labels",
			Desc: "Needed only when strict_labels is on; otherwise labels are created on first use.",
			Body: labelsReq{}, Resp: labelsCreated{},
		},
		{
			Method: "GET", Path: "/v1/settings", Handler: s.getSettings,
			Tag: "workspace", ID: "getSettings", Summary: "Workspace settings",
			Resp: engine.SettingsView{},
		},
		{
			Method: "PATCH", Path: "/v1/settings", Handler: s.patchSettings, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "workspace", ID: "updateSettings", Summary: "Update workspace settings",
			Body: engine.SettingsInput{}, Resp: engine.SettingsView{},
		},

		// --- people and sessions --------------------------------------------
		{
			Method: "GET", Path: "/v1/identities", Handler: s.listIdentities, Scope: model.ScopeAdmin,
			Tag: "access", ID: "listIdentities", Summary: "List the people invited to sign in",
			Resp: identitiesResp{},
		},
		{
			Method: "POST", Path: "/v1/identities", Handler: s.createIdentity, Scope: model.ScopeAdmin,
			Tag: "access", ID: "createIdentity", Summary: "Invite someone to sign in through OIDC",
			Desc: "Their first sign-in with this email (verified by the provider) binds their provider account; later sign-ins match that account. " +
				"An email can be invited to one workspace.",
			Body: identityReq{}, Resp: control.Identity{}, Status: http.StatusCreated,
		},
		{
			Method: "DELETE", Path: "/v1/identities/{id}", Handler: s.deleteIdentity, Scope: model.ScopeAdmin,
			Tag: "access", ID: "deleteIdentity", Summary: "Remove a person",
			Desc: "Removes them as a member: the same as `DELETE /v1/members/{principal}` for their principal, `transfer_to` included.",
			Body: removeReq{}, Status: http.StatusNoContent,
		},
		{
			Method: "GET", Path: "/v1/people", Handler: s.listPeople,
			Tag: "access", ID: "listPeople", Summary: "List the workspace's members",
			Desc: "Everyone who can be assigned: people and service principals, with the email of their invite when they have one. " +
				"`all=true` adds former members (removed; still named on history).",
			Query: peopleQuery{}, Resp: peopleResp{},
		},
		{
			Method: "POST", Path: "/v1/members", Handler: s.addMember, Scope: model.ScopeAdmin,
			Tag: "access", ID: "addMember", Summary: "Add a member",
			Desc: "Makes a principal a member with no credentials (a no-op if it already is one). " +
				"It re-adds a former member: the deliberate way to bring the same person back before inviting them again. " +
				"Inviting someone or minting a token for a service principal also adds them.",
			Body: memberReq{}, Status: http.StatusNoContent,
		},
		{
			Method: "DELETE", Path: "/v1/members/{principal}", Handler: s.removeMember, Scope: model.ScopeAdmin,
			Tag: "access", ID: "removeMember", Summary: "Remove a member",
			Desc: "Deletes their invite, ends their sessions and revokes every token acting as them or owned by them, " +
				"then unassigns their open tickets (or, with `transfer_to`, reassigns them to that member) and releases their leases. Done and cancelled tickets keep the assignee. " +
				"A `transfer_to` that isn't a current member other than them, or that would lose its last credential with theirs (a service principal whose only token they minted), is refused (`unknown_assignee`) before anything changes. " +
				"Any service principal this leaves with no credential (one they minted a token for) is removed too, its open tickets unassigned. " +
				"To hand a service principal's open tickets to someone, remove it here with `transfer_to` rather than revoking its last credential. " +
				"You can't remove yourself or the last admin. Running it again finishes an interrupted removal.",
			Body: removeReq{}, Resp: engine.RemoveResult{},
		},
		{
			Method: "GET", Path: "/v1/sessions", Handler: s.listSessions, Scope: model.ScopeAdmin,
			Tag: "access", ID: "listSessions", Summary: "List the workspace's browser sessions",
			Resp: sessionsResp{},
		},
		{
			Method: "DELETE", Path: "/v1/sessions/{id}", Handler: s.revokeSession, Scope: model.ScopeAdmin,
			Tag: "access", ID: "revokeSession", Summary: "End a browser session",
			Desc:   "Signs that browser out at once, including its open WebSocket stream.",
			Status: http.StatusNoContent,
		},
		{
			Method: "GET", Path: "/v1/audit", Handler: s.listAudit, Scope: model.ScopeAdmin,
			Tag: "access", ID: "listAudit", Summary: "Read the workspace's audit log",
			Desc: "Control-plane changes, newest first: tokens minted, rotated and revoked; members invited and removed; " +
				"identities linked; browser sign-ins and sessions ended; device and MCP client approvals; CI policies added and removed. " +
				"Each names the credential that made the change by its listed id, and the actor (none for qt admin and an MCP client's code replay); never a secret or an invitee's email. " +
				"Ticket and workspace settings changes are in the event log (GET /v1/changes), not here. Kept forever.",
			Query: auditQuery{}, Resp: auditResp{},
		},

		// --- CI trust (T-133) ----------------------------------------------
		{
			Method: "GET", Path: "/v1/ci/policies", Handler: s.listCIPolicies, Scope: model.ScopeAdmin,
			Tag: "access", ID: "listCIPolicies", Summary: "List the CI trust policies",
			Resp: ciPoliciesResp{},
		},
		{
			Method: "POST", Path: "/v1/ci/policies", Handler: s.createCIPolicy, Scope: model.ScopeAdmin,
			Tag: "access", ID: "createCIPolicy", Summary: "Trust a CI provider's job tokens",
			Desc: "A CI job whose OIDC token comes from `issuer` with `audience`, a `sub` matching `subject` and matching `claims` exchanges it " +
				"(`POST /v1/auth/ci/token`) for a short-lived token acting as `principal`, which joins the workspace as a member. " +
				"Scope is read or write, never admin. The issuer must be allowed by the server's operator: " +
				"https://gitlab.com and https://token.actions.githubusercontent.com always are; `qt serve --ci-issuer` adds self-hosted ones.",
			Body: ciPolicyReq{}, Resp: control.CIPolicy{}, Status: http.StatusCreated,
		},
		{
			Method: "DELETE", Path: "/v1/ci/policies/{id}", Handler: s.deleteCIPolicy, Scope: model.ScopeAdmin,
			Tag: "access", ID: "deleteCIPolicy", Summary: "Remove a CI trust policy",
			Desc: "Also revokes the live tokens exchanged under it. Removing the policy's principal as a member removes its policies too. " +
				"If this was its principal's last credential (no invite, token or other policy), the principal is removed from the workspace: its open tickets are unassigned and its leases released.",
			Status: http.StatusNoContent,
		},
		{
			Method: "POST", Path: "/v1/auth/ci/token", Handler: s.ciToken, Public: true,
			Tag: "session", ID: "exchangeCIToken", Summary: "Exchange a CI job's OIDC token for a cutie token",
			Desc: "Verifies the JWT against its issuer's keys, expiry and audience, and matches it against the trust policies. " +
				"The token lasts 15 minutes and can't be refreshed, mint tokens or sign in a browser. " +
				"A mismatch is 401 with a hint naming what didn't match. `qt` does this itself in CI when CUTIE_URL is set and CUTIE_TOKEN isn't.",
			Body: ciTokenReq{}, Resp: ciTokenResp{}, Status: http.StatusCreated,
		},
		{
			Method: "GET", Path: "/v1/cli", Handler: s.cliBinary, Public: true, RawResp: true,
			Tag: "session", ID: "downloadCLI", Summary: "Download the qt binary this server runs",
			Desc:  "For CI setup (the GitHub Action, the GitLab component): a client that matches the server. Only the server's own platform is available.",
			Query: cliQuery{},
		},

		// --- outbound webhooks (T-101) --------------------------------------
		{
			Method: "GET", Path: "/v1/hooks", Handler: s.listHooks, Scope: model.ScopeAdmin,
			Tag: "hooks", ID: "listHooks", Summary: "List outbound webhooks",
			Desc: "Each hook's destination (`dest`, the URL's origin: the URL itself can carry a credential and is never listed), filter, state, " +
				"cursor and `lag` (events in the log past the cursor). A failing hook has paused after a sustained outage or a `cursor_reset` " +
				"(the log no longer has the event it delivered last: restored from a backup); `last_error` says which. " +
				"An enabled hook that is retrying shows `last_error` and `retrying_since`.",
			Resp: hooksResp{},
		},
		{
			Method: "POST", Path: "/v1/hooks", Handler: s.createHook, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "hooks", ID: "createHook", Summary: "Register an outbound webhook",
			Desc: "The URL receives the board's events as they commit: POSTs of `{events, cursor}` (events as `/v1/changes` returns them), " +
				"in order, one request in flight, matching events only. Delivery is at least once: dedupe on `seq`. " +
				"Each request is signed: `X-Cutie-Signature: sha256=<hex HMAC-SHA256(secret, X-Cutie-Timestamp + \".\" + body)>`; reject stale timestamps. " +
				"Starts at the log head unless `since` is given. Loopback, private and link-local addresses are refused unless the server allows them. " +
				"The secret is returned here and on rotation only.",
			Body: hookCreateReq{}, Resp: HookCreated{}, Status: http.StatusCreated,
		},
		{
			Method: "PATCH", Path: "/v1/hooks/{id}", Handler: s.updateHook, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "hooks", ID: "updateHook", Summary: "Change, disable or re-enable a webhook",
			Desc: "Changes the URL or filter (from the cursor onward), or `enabled`. Re-enabling a failing hook resumes from its cursor and delivers the backlog; " +
				"after a `cursor_reset` that re-sends seqs the receiver has seen, so it must forget seqs above the cursor first (or reset the hook instead).",
			Body: hookPatchReq{}, Resp: HookView{},
		},
		{
			Method: "POST", Path: "/v1/hooks/{id}/reset", Handler: s.resetHook, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "hooks", ID: "resetHook", Summary: "Skip a webhook's backlog: move its cursor to the log head",
			Desc: "Clears a failing state. The events after `from`, through `cursor`, are never delivered.",
			Resp: HookReset{},
		},
		{
			Method: "POST", Path: "/v1/hooks/{id}/secret", Handler: s.rotateHookSecret, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "hooks", ID: "rotateHookSecret", Summary: "Rotate a webhook's signing secret",
			Desc: "Later deliveries are signed with the new secret, returned once. History records the rotation, never the secret.",
			Resp: HookSecretRotated{},
		},
		{
			Method: "DELETE", Path: "/v1/hooks/{id}", Handler: s.deleteHook, Scope: model.ScopeAdmin, Idempotent: true,
			Tag: "hooks", ID: "deleteHook", Summary: "Delete a webhook",
			Status: http.StatusNoContent,
		},

		// --- tokens ---------------------------------------------------------
		{
			Method: "GET", Path: "/v1/tokens", Handler: s.listTokens,
			Tag: "tokens", ID: "listTokens", Summary: "List your tokens",
			Desc:  "The tokens you own. An admin passes `all=true` for every token in the workspace, including those made on the server (no `owner`).",
			Query: tokensQuery{}, Resp: tokensResp{},
		},
		{
			Method: "POST", Path: "/v1/tokens", Handler: s.createToken,
			Tag: "tokens", ID: "createToken", Summary: "Mint a token",
			Desc: "Tokens never create tokens: only a browser signed in with SSO (OIDC) mints, at most its own scope; the token acts as you and you own it. " +
				"An admin may name another `principal` (a service token such as ci-bot), which the admin owns. " +
				"A bearer token or a token sign-in is `forbidden`; `qt admin token add` mints on the server. " +
				"With `qt serve --insecure-token-minting` they may mint too, and the new token is owned by the minting token's owner (its principal when it has none, as for a `qt admin` token); " +
				"revoking the minting token does not revoke it. A CI token never mints. " +
				"The raw token is returned once; only its hash is stored.",
			Body: tokenReq{}, Resp: tokenCreated{}, Status: http.StatusCreated,
		},
		{
			Method: "DELETE", Path: "/v1/tokens/{id}", Handler: s.revokeToken,
			Tag: "tokens", ID: "revokeToken", Summary: "Revoke a token",
			Desc: "One of yours, at most your own scope; an admin may revoke any. Any credential may revoke, and only that token goes. Takes effect immediately, including open WebSocket streams. " +
				"A service principal (one with no invite) left with no credential by this is removed from the workspace " +
				"as `DELETE /v1/members/{principal}` would: its open tickets are unassigned and its leases released; done and cancelled tickets keep it. " +
				"People are never removed this way, and neither are you. To replace a credential, rotate it; to hand the open tickets to someone, use `DELETE /v1/members/{principal}` with `transfer_to`.",
			Status: http.StatusNoContent,
		},
		{
			Method: "POST", Path: "/v1/tokens/{id}/rotate", Handler: s.rotateToken,
			Tag: "tokens", ID: "rotateToken", Summary: "Rotate a token",
			Desc: "Replaces a token's secret in one step: the way to replace a credential, routinely or after a leak. " +
				"Which tokens you may rotate is as for revoke: one of yours, at most your own scope; an admin may rotate any. " +
				"Who may rotate is as for a mint: a browser signed in with SSO (OIDC), or a token only with `qt serve --insecure-token-minting`; otherwise `forbidden`. " +
				"The new token keeps the old one's principal, owner, scope and name. " +
				"The old token stops working at once, and so do sign-ins made with it. Membership, assignments and leases are untouched. " +
				"The raw token is returned once, with a new id (ids come from the secret). " +
				"Device sign-in, MCP client and CI tokens don't rotate (`invalid`): their own flows replace them.",
			Resp: tokenCreated{},
		},
	}
}

// --- request and response bodies --------------------------------------------

type sessionReq struct {
	Token string `json:"token" jsonschema:"API token cutie_..."`
}

type claimReq struct {
	engine.ClaimInput
	TTL json.RawMessage `json:"ttl,omitempty"`
}

type claimIDsReq struct {
	engine.ClaimIDsInput
	TTL json.RawMessage `json:"ttl,omitempty"`
}

type transitionReq struct {
	IfVersion *uint64 `json:"if_version,omitempty" jsonschema:"compare-and-set: fail with version_conflict unless the ticket is at this version"`
}

type advanceReq struct {
	To        string  `json:"to,omitempty" jsonschema:"target status (default: the next status in order); transitions are open, so any status works"`
	Hold      bool    `json:"hold,omitempty" jsonschema:"keep your lease in the new status, in the same transaction (you must hold it); default: the move releases it"`
	IfVersion *uint64 `json:"if_version,omitempty" jsonschema:"compare-and-set: fail with version_conflict unless the ticket is at this version"`
}

type commentReq struct {
	Body    string `json:"body"`
	Outcome string `json:"outcome,omitempty" enum:"passed,failed" jsonschema:"optional: marks this comment as the author's stage result (passed or failed), a report to whoever drives the ticket; omit for an ordinary comment"`
}

type commentsResp struct {
	Comments []model.Comment `json:"comments"`
}

type batchReq struct {
	Ops []engine.BatchOp `json:"ops" jsonschema:"1-500 operations applied in order"`
}

type snapshotResp struct {
	*engine.Board
	Me            Me     `json:"me"`
	WorkspaceName string `json:"workspace_name"`
	Version       string `json:"version" jsonschema:"the server's build (short git commit), or dev"`
}

type projectsResp struct {
	Projects []engine.ProjectView `json:"projects"`
}

type statusesReq struct {
	Statuses []engine.StatusInput `json:"statuses"`
}

type statusesResp struct {
	Statuses []model.Status `json:"statuses"`
}

type labelsReq struct {
	Labels []string `json:"labels"`
}

type labelsResp struct {
	Labels []engine.LabelInfo `json:"labels"`
}

type labelsCreated struct {
	Created []string `json:"created" jsonschema:"labels that did not exist before"`
}

// AuthMethods says what the sign-in page can offer.
type AuthMethods struct {
	OIDC     bool   `json:"oidc,omitempty" jsonschema:"sign-in through an OpenID Connect provider is configured"`
	OIDCName string `json:"oidc_name,omitempty" jsonschema:"the provider's label for the sign-in button"`
}

type identitiesResp struct {
	Identities []control.Identity `json:"identities"`
}

type identityReq struct {
	Email     string `json:"email" jsonschema:"the address the provider vouches for"`
	Principal string `json:"principal" jsonschema:"who they act as here: 1-64 of a-z 0-9 - _ ., not me, - or system"`
	Scope     string `json:"scope" enum:"read,write,admin"`
}

type sessionsResp struct {
	Sessions []control.SessionInfo `json:"sessions"`
}

type auditQuery struct {
	Actor  string   `query:"actor" jsonschema:"only this principal's actions"`
	Action []string `query:"action" jsonschema:"only these actions (repeat or comma list)"`
	Since  string   `query:"since" jsonschema:"only entries at or after this time (RFC 3339)"`
	Cursor uint64   `query:"cursor" jsonschema:"next_cursor from the previous page: entries older than it"`
	Limit  int      `query:"limit" jsonschema:"default 50, at most 500"`
}

type auditResp struct {
	Entries    []control.AuditEntry `json:"entries"`
	NextCursor uint64               `json:"next_cursor,omitempty"`
}

type tokensResp struct {
	Tokens []control.TokenInfo `json:"tokens"`
}

type tokenReq struct {
	Scope string `json:"scope" enum:"read,write,admin" jsonschema:"at most your own"`
	Name  string `json:"name,omitempty" jsonschema:"a label for listing and revoking, e.g. laptop or claude-code (at most 64 bytes)"`
	// Principal defaults to the caller's own.
	Principal string `json:"principal,omitempty" jsonschema:"who acts with this token; default you. Another principal (a service token) needs admin"`
}

type tokensQuery struct {
	All bool `query:"all" jsonschema:"admin: every token in the workspace, not just yours"`
}

type tokenCreated struct {
	Token string            `json:"token" jsonschema:"the raw token; shown only once"`
	Info  control.TokenInfo `json:"info"`
}

// --- query parameters (documentation only; parsed by engine.ParseQueryValues
// and the handlers) ----------------------------------------------------------

type fieldsQuery struct {
	Fields string `query:"fields" jsonschema:"comma list of fields; +field adds to the defaults; all for everything, comments included"`
}

type ticketQuery struct {
	Project  string   `query:"project" jsonschema:"only this project's tickets (its prefix, e.g. AUTH)"`
	Status   []string `query:"status" jsonschema:"status names (repeat or comma list)"`
	Category []string `query:"category" enum:"todo,active,done,cancelled"`
	Label    []string `query:"label" jsonschema:"all must match; key:* matches any value"`
	Assignee string   `query:"assignee" jsonschema:"comma list of me, - (unassigned) and principal names; any matches, e.g. me,-"`
	Reporter string   `query:"reporter" jsonschema:"who created the ticket: principal or me"`
	Parent   string   `query:"parent" jsonschema:"only children of this ticket"`
	Ready    bool     `query:"ready" jsonschema:"computed: open, in the ready status, nothing blocking"`
	Blocked  bool     `query:"blocked" jsonschema:"has unfinished dependencies"`
	Leased   bool     `query:"leased"`
	Q        string   `query:"q" jsonschema:"full-text search over title, body and comments, words stemmed; word* for prefix. Hits match every word; if none does, those matching any word, best first, with match: any in the response. In relevance order, fewer than 50 every-word hits are followed by the 10 best that match only some words: match: any, and every_word counts the hits before them. Over 10,000 every-word matches is too_broad. At most 64 words (claim-next is two) and 2,048 bytes, else invalid"`
	Match    string   `query:"match" enum:"all,any" jsonschema:"with q: all = every word only, any = any word; default every word, then partial matches (see q)"`
	Order    string   `query:"order" enum:"n,-n,priority,relevance" jsonschema:"relevance (best match first; the default with q), n (oldest first; the default otherwise), -n, or priority"`
	Cursor   string   `query:"cursor" jsonschema:"next_cursor from the previous page"`
	Limit    int      `query:"limit"`
	Fields   string   `query:"fields" jsonschema:"comma list of fields; +field adds to the defaults; all for everything but comments, which only a single-ticket read returns"`
}

type labelsQuery struct {
	In    []string `query:"in" jsonschema:"keep labels matching any pattern (repeat or comma list)"`
	NotIn []string `query:"not_in" jsonschema:"drop labels matching any pattern; applied after in"`
}

type deleteQuery struct {
	IfVersion uint64 `query:"if_version" jsonschema:"required (here or as If-Match): the version you read"`
}

type historyQuery struct {
	Since uint64 `query:"since" jsonschema:"events after this cursor"`
	Limit int    `query:"limit"`
}

type changesQuery struct {
	Since         uint64   `query:"since" jsonschema:"cursor from the previous response or the snapshot seq"`
	SinceTS       string   `query:"since_ts" jsonschema:"cursor_ts from the previous response; detects history resets"`
	Wait          string   `query:"wait" jsonschema:"long-poll up to this long when nothing is new: seconds or a duration like 30s"`
	Types         []string `query:"types" jsonschema:"event types or prefixes to include; comment.outcome matches comment.added events that carry an outcome (an author's stage result), from anyone: exclude_actors never drops them, on purpose, so a driver sharing its token with its workers still sees their outcomes"`
	IDs           []string `query:"ids" jsonschema:"only events for these tickets"`
	Project       string   `query:"project" jsonschema:"only events for this project's tickets (its prefix, e.g. AUTH)"`
	ExcludeActors []string `query:"exclude_actors" jsonschema:"drop events by these principals; me is you. Intentionally keeps outcome comments matched by the comment.outcome type: they are reports to whoever drives the ticket"`
	Limit         int      `query:"limit"`
}

type watchQuery struct {
	Since         uint64   `query:"since" jsonschema:"resume after this cursor"`
	SinceTS       string   `query:"since_ts" jsonschema:"cursor_ts paired with since; detects history resets"`
	Types         []string `query:"types" jsonschema:"event types or prefixes to include; comment.outcome matches comment.added events that carry an outcome (an author's stage result), from anyone: exclude_actors never drops them, on purpose, so a driver sharing its token with its workers still sees their outcomes"`
	IDs           []string `query:"ids" jsonschema:"only events for these tickets"`
	Project       string   `query:"project" jsonschema:"only events for this project's tickets (its prefix, e.g. AUTH)"`
	ExcludeActors []string `query:"exclude_actors" jsonschema:"drop events by these principals; me is you. Intentionally keeps outcome comments matched by the comment.outcome type: they are reports to whoever drives the ticket"`
}

type wsQuery struct {
	Since   uint64 `query:"since" jsonschema:"resume after this cursor (the snapshot seq)"`
	SinceTS string `query:"since_ts"`
}
