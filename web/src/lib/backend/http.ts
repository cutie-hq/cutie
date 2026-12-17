import {
	ApiError,
	fmtId,
	internId,
	parseId,
	prefixOf,
	type Attachment,
	type Link,
	type Change,
	type Comment,
	type Label,
	type Priority,
	type Project,
	type Snapshot,
	type Status,
	type Ticket,
	type TicketPatch,
	type PassedOutcomes
} from '$lib/types';
import type {
	AuthMethods,
	DeviceApproveRequest,
	DeviceInfo,
	OAuthDecision,
	OAuthRedirect,
	OAuthRequest,
	CIPoliciesResponse,
	CIPolicy,
	CIPolicyInput,
	Hook,
	HookCreateInput,
	HookCreated,
	HookPatch,
	HookReset,
	HookSecret,
	HooksResponse,
	IdentitiesResponse,
	Identity,
	IdentityRequest,
	PeopleResponse,
	Person,
	RemoveRequest,
	RemoveResult,
	SessionInfo,
	SessionsResponse,
	AuditResponse,
	TokenCreated,
	TokenInfo,
	TokenRequest,
	TokensResponse,
	AttachResult,
	CommentRequest,
	CommentResult,
	CommentsResponse,
	CreateInput,
	DeleteResult,
	ErrorEnvelope,
	History,
	Me,
	ProjectInput,
	ProjectPatch,
	QueryResult,
	ServerEvent,
	SessionRequest,
	SnapshotResponse,
	StatusesRequest,
	StatusesResponse,
	TicketView,
	UpdateInput,
	Vocabulary,
	WriteResult,
	WsFrame,
	AgentsPassed
} from '$lib/api/types';
import type { Backend, Subscriber } from './transport';

/*
 * The real backend: REST for reads and writes, a WebSocket for the live
 * stream (`qt serve` /v1/snapshot + /v1/ws). Server events are diffs; this
 * class keeps a shadow copy of every ticket and folds each event into it, so
 * the store always receives full post-images (the Change contract).
 */

/** An event payload: the full field map for ticket.created, a diff otherwise. */
type EventData = NonNullable<ServerEvent['data']>;

const RESET_CLOSE = 4410;
const UNAUTHORIZED_CLOSE = 4401;

export class HttpBackend implements Backend {
	private tickets = new Map<number, Ticket>();
	private projects: Project[] = [];
	private statuses: Status[] = [];
	private members: string[] = [];
	private labelIds = new Map<string, number>();
	private freshLabels: Label[] = [];
	private me = '';
	private cursor = 0;
	private cursorTs = '';

	// ── requests ───────────────────────────────────────────────────────────

	private req = req;

	// ── labels: the server speaks names, the UI keys by small ints ─────────

	private label(name: string): number {
		let id = this.labelIds.get(name);
		if (id === undefined) {
			id = this.labelIds.size + 1;
			this.labelIds.set(name, id);
			this.freshLabels.push({ id, name });
		}
		return id;
	}

	private labelList(names: unknown): number[] | undefined {
		if (!Array.isArray(names) || names.length === 0) return undefined;
		// Intern in the server's order (label id order, so creation order) first:
		// labels new to this page join the vocabulary in that order, which
		// label colours rely on ($lib/labelColors).
		const list = names.map(String);
		for (const n of list) this.label(n);
		// Ordered by name so chips read area:..., kind:..., risk:... consistently.
		return list.sort().map((n) => this.label(n));
	}

	private statusName(id: number) {
		return this.statuses.find((s) => s.id === id)?.name;
	}

	private statusId(name: unknown) {
		return this.statuses.find((s) => s.name === name)?.id;
	}

	/** The project a ticket id names, by its prefix (fixed once it has issued ids). */
	private projectOf(id: string): number {
		const p = prefixOf(id);
		return this.projects.find((x) => x.prefix === p)?.id ?? 0;
	}

	// ── snapshot ───────────────────────────────────────────────────────────

	async load(): Promise<Snapshot> {
		const s = await this.req<SnapshotResponse>('GET', '/v1/snapshot');
		// The ready status, read after the snapshot so any later change replays
		// through the stream (settings.updated). The vocabulary reads statuses
		// and settings together, so the name resolves to the id it meant even
		// across a rename since the snapshot; ids never change.
		const vocab = await this.req<Vocabulary>('GET', '/v1/vocabulary');
		const readyStatusId = vocab.statuses.find((st) => st.name === vocab.settings.ready_status)?.id ?? 0;
		this.tickets.clear();
		this.freshLabels = [];
		this.projects = s.projects;
		this.statuses = s.statuses;
		this.members = s.members ?? [];
		this.me = s.me.principal;
		// labelIds survives reloads: a name keeps its id, so ids the store
		// holds (an active label filter) still mean the same label after a reset.
		const labels = s.labels.map((name) => ({ id: this.label(name), name }));
		// Rows refer to each other by the server's internal number; the UI keys
		// tickets by its own number for the id (see $lib/ids).
		const ns = new Map(s.tickets.map((r) => [r.n, internId(r.id)]));
		const n = (x: number | undefined) => (x ? ns.get(x) : undefined);
		for (const r of s.tickets) {
			const deps = r.depends_on?.map(n).filter((x): x is number => !!x);
			this.tickets.set(n(r.n)!, {
				n: n(r.n)!,
				project: this.projectOf(r.id),
				title: r.title,
				status_id: r.status_id,
				priority: r.priority,
				assignee: r.assignee || undefined,
				reporter: r.reporter || undefined,
				labels: this.labelList(r.labels),
				parent: n(r.parent),
				depends_on: deps?.length ? deps : undefined,
				version: r.version,
				created_at: r.created_at,
				updated_at: r.updated_at,
				lease: r.lease
			});
		}
		this.cursor = s.seq;
		this.cursorTs = '';
		// Labels only seen on tickets (not in the vocabulary) were minted above.
		labels.push(...this.freshLabels.filter((l) => !s.labels.includes(l.name)));
		this.freshLabels = [];
		return {
			seq: s.seq,
			me: s.me.principal,
			scope: s.me.scope,
			canMint: s.me.can_mint ?? false,
			local: s.me.local ?? false,
			workspace: s.workspace_name,
			version: s.version,
			projects: s.projects,
			statuses: s.statuses,
			labels,
			members: this.members,
			agents: s.agents ?? [],
			tickets: [...this.tickets.values()],
			readyStatusId
		};
	}

	// ── live stream ────────────────────────────────────────────────────────

	subscribe(_since: number, sub: Subscriber): () => void {
		let ws: WebSocket | null = null;
		let stopped = false;
		let attempt = 0;
		let timer: ReturnType<typeof setTimeout> | undefined;
		let reset = false;

		const retry = () => {
			if (stopped) return;
			const delay = Math.min(5000, 250 * 2 ** attempt++) * (0.5 + Math.random() / 2);
			timer = setTimeout(connect, delay);
		};

		const resync = async () => {
			try {
				sub.onReset(await this.load());
				attempt = 0;
				connect();
			} catch (e) {
				if (e instanceof ApiError && e.code === 'unauthorized') sub.onLink('signed-out');
				else retry();
			}
		};

		const connect = () => {
			if (stopped) return;
			const q = new URLSearchParams({ since: String(this.cursor) });
			if (this.cursorTs) q.set('since_ts', this.cursorTs);
			const proto = location.protocol === 'https:' ? 'wss' : 'ws';
			let greeted = false;
			ws = new WebSocket(`${proto}://${location.host}/v1/ws?${q}`);
			ws.onmessage = (m) => {
				const f = JSON.parse(m.data as string) as WsFrame;
				if (f.type === 'hello') {
					greeted = true;
					attempt = 0;
					sub.onLink('live');
				} else if (f.type === 'events') {
					const out: Change[] = [];
					for (const e of f.events ?? []) {
						if (e.seq <= this.cursor) continue; // already applied
						const c = this.fold(e);
						this.cursor = e.seq;
						this.cursorTs = e.ts;
						if (c) out.push(c);
					}
					if (this.freshLabels.length) {
						out.unshift({ seq: this.cursor, ts: '', actor: '', type: 'labels.created', labels: this.freshLabels });
						this.freshLabels = [];
					}
					if (out.length) sub.onChanges(out);
				} else if (f.type === 'reset') {
					reset = true;
				}
			};
			ws.onclose = async (ev) => {
				ws = null;
				if (stopped) return;
				if (reset || ev.code === RESET_CLOSE) {
					reset = false;
					sub.onLink('reconnecting');
					resync();
					return;
				}
				sub.onLink('reconnecting');
				// A refused upgrade carries no status, and 4401 means the token
				// was revoked mid-stream; ask whether we are still signed in.
				if (!greeted || ev.code === UNAUTHORIZED_CLOSE) {
					try {
						await this.req<Me>('GET', '/v1/me');
					} catch (e) {
						if (e instanceof ApiError && e.code === 'unauthorized') {
							sub.onLink('signed-out');
							return;
						}
					}
				}
				retry();
			};
		};

		sub.onLink('connecting');
		connect();
		return () => {
			stopped = true;
			clearTimeout(timer);
			ws?.close(1000);
		};
	}

	/** Fold one server event into the shadow state; return the change for the store. */
	private fold(e: ServerEvent): Change | null {
		const d = e.data ?? {};
		const n = e.type === 'ticket.created' && e.id ? internId(e.id) : parseId(e.id);
		const base = { seq: e.seq, ts: e.ts, actor: e.actor, type: e.type };
		const cur = n ? this.tickets.get(n) : undefined;

		switch (e.type) {
			case 'ticket.created': {
				// An import's payload carries the original reporter and time (T-238);
				// otherwise they are the creating event's actor and time.
				const created = typeof d.created_at === 'string' ? d.created_at : e.ts;
				const blank = { n: n!, project: this.projectOf(e.id ?? ''), title: '', status_id: 0, priority: 2 as Priority, version: 0, created_at: created, updated_at: e.ts };
				const reporter = typeof d.reporter === 'string' ? d.reporter : e.actor;
				const t = { ...this.patchTicket(blank, d, e.ts), reporter: reporter || undefined };
				this.tickets.set(t.n, t);
				return { ...base, ticket: t, summary: 'created', text: true };
			}
			case 'ticket.updated': {
				if (!cur) return null;
				const summary = this.describe(cur, d);
				const t = this.patchTicket(cur, d, e.ts);
				this.tickets.set(t.n, t);
				return { ...base, ticket: t, summary, text: 'title' in d || 'body' in d };
			}
			case 'lease.acquired': {
				if (!cur) return null;
				const t = { ...cur, lease: { holder: String(d.holder), ...(d.agent ? { agent: String(d.agent) } : {}), status_id: Number(d.status_id ?? cur.status_id), acquired_at: e.ts, renewed_at: e.ts, expires_at: String(d.expires_at) } };
				this.tickets.set(t.n, t);
				return { ...base, ticket: t, summary: 'claimed' };
			}
			case 'lease.renewed': {
				if (!cur?.lease) return null;
				const t = { ...cur, lease: { ...cur.lease, renewed_at: e.ts, expires_at: String(d.expires_at) } };
				this.tickets.set(t.n, t);
				return { ...base, ticket: t, summary: 'heartbeat' };
			}
			case 'lease.released':
			case 'lease.expired': {
				if (!cur) return null;
				const t = { ...cur, lease: undefined };
				this.tickets.set(t.n, t);
				const holder = String(d.holder ?? '');
				const summary = e.type === 'lease.expired' ? `lease expired (${holder})` : d.reason === 'status_changed' ? `lease ended (${holder})` : 'released the lease';
				return { ...base, ticket: t, summary };
			}
			case 'ticket.deleted':
				if (!cur) return null;
				this.tickets.delete(cur.n);
				return { ...base, deleted: cur.n, summary: 'deleted' };
			case 'comment.added':
				if (!n) return null;
				return {
					...base,
					// An imported comment carries its original author and time (T-238).
					comment: {
						id: Number(d.comment),
						author: typeof d.author === 'string' ? d.author : e.actor,
						body: String(d.body ?? ''),
						...(d.outcome ? { outcome: d.outcome as Comment['outcome'] } : {}),
						created_at: typeof d.created_at === 'string' ? d.created_at : e.ts,
						n
					},
					...(d.outcome === 'passed' ? { passed: { principal: e.actor, ...(d.agent ? { agent: String(d.agent) } : {}) } } : {}),
					summary: d.outcome ? `outcome: ${d.outcome}` : 'commented'
				};
			case 'comment.deleted':
				if (!n) return null;
				return { ...base, deletedComment: { id: Number(d.comment), n }, summary: 'deleted a comment' };
			case 'attachment.added':
				if (!n) return null;
				return { ...base, attachment: { id: Number(d.attachment), n }, summary: `attached ${d.name}` };
			case 'attachment.removed':
				if (!n) return null;
				return { ...base, removedAttachment: { id: Number(d.attachment), n }, summary: 'removed an attachment' };
			case 'statuses.set':
				this.statuses = (d.statuses as Status[]) ?? this.statuses;
				return { ...base, statuses: this.statuses, summary: 'changed statuses' };
			case 'settings.updated':
				return { ...base, readyStatusId: Number(d.ready_status_id), summary: 'changed settings' };
			case 'labels.created':
				for (const name of (d.labels as string[]) ?? []) this.label(name);
				return null; // announced with the batch (freshLabels)
			case 'project.created':
			case 'project.updated':
			case 'project.deleted': {
				const id = Number(d.id);
				const cur = this.projects.find((p) => p.id === id);
				if (e.type === 'project.deleted') this.projects = this.projects.filter((p) => p.id !== id);
				else if (cur) this.projects = this.projects.map((p) => (p.id === id ? { ...p, ...(d as Partial<Project>), id } : p));
				else this.projects = [...this.projects, { id, prefix: String(d.prefix), name: String(d.name) }].sort((a, b) => a.id - b.id);
				return { ...base, projects: this.projects, summary: e.type.replace('project.', '') + ' a project' };
			}
			case 'member.added':
			case 'member.removed': {
				const p = String(d.principal);
				const rest = this.members.filter((m) => m !== p);
				this.members = e.type === 'member.added' ? [...rest, p].sort() : rest;
				return { ...base, members: this.members, summary: (e.type === 'member.added' ? 'added ' : 'removed ') + p };
			}
			case 'agent.added': {
				const agent = { principal: String(d.principal), ...(d.agent ? { agent: String(d.agent) } : {}), avatar: Number(d.avatar) };
				return { ...base, agent, summary: 'avatar for ' + agent.principal + (agent.agent ? ` (${agent.agent})` : '') };
			}
			case 'hook.created':
			case 'hook.updated':
			case 'hook.deleted':
				// Outbound webhook config (T-101): the UI has no hooks view yet,
				// and no board state depends on it. Ticket history never holds
				// these (they name no ticket).
				return null;
			default:
				return null;
		}
	}

	/** Apply a create field map or an update diff (internal/engine diffMap). */
	private patchTicket(cur: Ticket, d: EventData, ts: string): Ticket {
		const t: Ticket = { ...cur, updated_at: ts };
		if ('title' in d) t.title = String(d.title);
		if ('body' in d) t.body = (d.body as string) || undefined;
		if ('priority' in d) t.priority = Number(d.priority) as Priority;
		if ('assignee' in d) t.assignee = (d.assignee as string) || undefined;
		if ('labels' in d) t.labels = this.labelList(d.labels);
		if ('parent' in d) t.parent = parseId(d.parent as string);
		if ('depends_on' in d) {
			const deps = ((d.depends_on as string[]) ?? []).map(parseId).filter((x): x is number => !!x);
			t.depends_on = deps.length ? deps : undefined;
		}
		const sid = 'status_id' in d ? Number(d.status_id) : 'status' in d ? this.statusId(d.status) : undefined;
		if (sid !== undefined && sid !== cur.status_id) {
			t.status_id = sid;
			t.lease = undefined; // a status change releases the lease
		}
		if ('version' in d) t.version = Number(d.version);
		return t;
	}

	/** Human summary of an update diff, for the history timeline. */
	private describe(cur: Ticket, d: EventData): string {
		const bits: string[] = [];
		if ('status' in d || 'status_id' in d) {
			const to = 'status' in d ? String(d.status) : this.statusName(Number(d.status_id));
			bits.push(`${this.statusName(cur.status_id) ?? '?'} → ${to}`);
		}
		if ('priority' in d) bits.push(`P${cur.priority} → P${d.priority}`);
		if ('assignee' in d) bits.push(d.assignee ? `assigned ${d.assignee}` : 'unassigned');
		if ('title' in d) bits.push('renamed');
		if ('body' in d) bits.push('edited the description');
		if ('labels' in d) bits.push('changed labels');
		if ('depends_on' in d) bits.push('changed dependencies');
		if ('links' in d) bits.push('changed links');
		if ('parent' in d) bits.push('changed parent');
		return bits.join(', ') || 'updated';
	}

	// ── reads ──────────────────────────────────────────────────────────────

	async body(n: number): Promise<string> {
		const v = await this.req<Pick<TicketView, 'body' | 'version'>>('GET', `/v1/tickets/${fmtId(n)}?fields=body,version`);
		const cur = this.tickets.get(n);
		if (cur && v.version === cur.version) this.tickets.set(n, { ...cur, body: v.body || undefined });
		return v.body ?? '';
	}

	/** Every page of GET /v1/tickets?q=, ids only (the board already has the rows). */
	async search(text: string, signal?: AbortSignal): Promise<number[]> {
		// word* on every term (the server expands a half-typed word past its
		// stem, T-44). match=all: the box filters the board, so it shows
		// tickets with every word, never the any-word fallback agents get;
		// order=n: the board has its own order, so skip the ranking (T-71).
		const words = text.trim().split(/\s+/).filter(Boolean);
		if (!words.length) return [];
		const fts = words.map((w) => (w.endsWith('*') ? w : `${w}*`)).join(' ');
		const out: number[] = [];
		let cursor = '';
		do {
			const q = new URLSearchParams({ q: fts, match: 'all', order: 'n', fields: 'id', limit: '500' });
			if (cursor) q.set('cursor', cursor);
			const r = await this.req<QueryResult>('GET', `/v1/tickets?${q}`, undefined, signal);
			for (const v of r.items) {
				const n = parseId(v.id);
				if (n) out.push(n);
			}
			cursor = r.next_cursor ?? '';
		} while (cursor);
		return out;
	}

	async comments(n: number): Promise<Comment[]> {
		const r = await this.req<CommentsResponse>('GET', `/v1/tickets/${fmtId(n)}/comments`);
		return r.comments ?? [];
	}

	async extras(n: number): Promise<{ attachments: Attachment[]; links: Link[] }> {
		const r = await this.req<Pick<TicketView, 'attachments' | 'links'>>('GET', `/v1/tickets/${fmtId(n)}?fields=attachments,links`);
		return { attachments: r.attachments ?? [], links: r.links ?? [] };
	}

	attachmentURL(n: number, id: number): string {
		return `/v1/tickets/${fmtId(n)}/attachments/${id}`;
	}

	/** A ticket's events, newest first, with summaries rebuilt by replaying them. */
	async history(n: number): Promise<Change[]> {
		const r = await this.req<History>('GET', `/v1/tickets/${fmtId(n)}/history?limit=500`);
		let t: Ticket = { n, project: this.projectOf(fmtId(n)), title: '', status_id: 0, priority: 2, version: 0, created_at: '', updated_at: '' };
		const out: Change[] = [];
		for (const e of r.events ?? []) {
			const d = e.data ?? {};
			let summary: string;
			switch (e.type) {
				case 'ticket.created':
					summary = 'created';
					t = this.patchTicket(t, d, e.ts);
					break;
				case 'ticket.updated':
					summary = this.describe(t, d);
					t = this.patchTicket(t, d, e.ts);
					break;
				case 'lease.acquired':
					summary = 'claimed';
					break;
				case 'lease.renewed':
					continue; // heartbeats would drown the timeline
				case 'lease.released':
					summary = d.reason === 'status_changed' ? 'lease ended' : 'released the lease';
					break;
				case 'lease.expired':
					summary = `lease expired (${d.holder})`;
					break;
				case 'comment.added':
					summary = d.outcome ? `outcome: ${d.outcome}` : 'commented';
					break;
				case 'comment.deleted':
					summary = 'deleted a comment';
					break;
				case 'attachment.added':
					summary = `attached ${d.name}`;
					break;
				case 'attachment.removed':
					summary = 'removed an attachment';
					break;
				default:
					summary = e.type;
			}
			out.push({ seq: e.seq, ts: e.ts, actor: e.actor, type: e.type, summary });
		}
		return out.reverse();
	}

	// ── writes ─────────────────────────────────────────────────────────────

	/** UI patch → wire fields shared by create and update (ids as PREFIX-n, status by name). */
	private wire(p: TicketPatch): UpdateInput {
		const out: UpdateInput = {};
		if (p.title !== undefined) out.title = p.title;
		if (p.body !== undefined) out.body = p.body;
		if (p.priority !== undefined) out.priority = p.priority;
		if (p.assignee !== undefined) out.assignee = p.assignee;
		if (p.labels !== undefined) out.labels = p.labels;
		if (p.depends_on !== undefined) out.depends_on = p.depends_on.map(fmtId);
		if (p.parent !== undefined) out.parent = p.parent ? fmtId(p.parent) : '';
		if (p.status_id !== undefined) out.status = this.statusName(p.status_id);
		return out;
	}

	async create(fields: TicketPatch & { title: string }): Promise<Ticket> {
		const project = this.projects.find((p) => p.id === fields.project)?.prefix;
		const r = await this.req<WriteResult, CreateInput>('POST', '/v1/tickets', { ...this.wire(fields), title: fields.title, project });
		const n = internId(r.id);
		const now = new Date().toISOString();
		const t = this.tickets.get(n) ?? {
			n,
			project: this.projectOf(r.id),
			title: fields.title.trim(),
			body: fields.body || undefined,
			status_id: fields.status_id ?? this.statuses[0]?.id ?? 1,
			priority: fields.priority ?? 2,
			labels: fields.labels ? this.labelList(fields.labels) : undefined,
			depends_on: fields.depends_on?.length ? fields.depends_on : undefined,
			version: r.version,
			created_at: now,
			updated_at: now
		};
		this.tickets.set(n, t);
		return t;
	}

	async update(n: number, ifVersion: number, patch: TicketPatch): Promise<Ticket> {
		const sent = this.wire(patch);
		const r = await this.req<WriteResult, UpdateInput>('PATCH', `/v1/tickets/${fmtId(n)}`, { if_version: ifVersion, ...sent });
		const cur = this.tickets.get(n);
		if (!cur) throw new ApiError('not_found', `${fmtId(n)} no longer exists.`);
		if (r.version <= cur.version) return cur; // no-op, or the event got here first
		// Title and body come back by name only (`true`): the server stored what we sent.
		const d: EventData = { ...(r.changed ?? {}), version: r.version };
		if (d.title === true) d.title = sent.title;
		if (d.body === true) d.body = sent.body;
		const t = this.patchTicket(cur, d, new Date().toISOString());
		this.tickets.set(n, t);
		return t;
	}

	async release(n: number): Promise<Ticket> {
		await this.req<WriteResult>('POST', `/v1/tickets/${fmtId(n)}/release`);
		const cur = this.tickets.get(n)!;
		const t = { ...cur, lease: undefined };
		this.tickets.set(n, t);
		return t;
	}

	async deleteTicket(n: number, ifVersion: number): Promise<void> {
		await this.req<DeleteResult>('DELETE', `/v1/tickets/${fmtId(n)}?if_version=${ifVersion}`);
		this.tickets.delete(n); // the stream's ticket.deleted then finds nothing to fold
	}

	async deleteComment(n: number, id: number): Promise<void> {
		await this.req<DeleteResult>('DELETE', `/v1/tickets/${fmtId(n)}/comments/${id}`);
	}

	async attach(n: number, file: File): Promise<void> {
		await this.req<AttachResult, Blob>('PUT', `/v1/tickets/${fmtId(n)}/attachments?name=${encodeURIComponent(file.name)}`, file);
	}

	async removeAttachment(n: number, id: number): Promise<void> {
		await this.req<DeleteResult>('DELETE', `/v1/tickets/${fmtId(n)}/attachments/${id}`);
	}

	async addComment(n: number, body: string): Promise<Comment> {
		const r = await this.req<CommentResult, CommentRequest>('POST', `/v1/tickets/${fmtId(n)}/comments`, { body });
		return { id: r.comment, author: this.me, body: body.trim(), created_at: new Date().toISOString() };
	}

	async putStatuses(next: Status[]): Promise<Status[]> {
		const r = await this.req<StatusesResponse, StatusesRequest>('PUT', '/v1/statuses', {
			statuses: next.map((s) => ({ id: s.id || undefined, name: s.name.trim(), category: s.category, position: s.position, satisfies_deps: !!s.satisfies_deps }))
		});
		this.statuses = r.statuses;
		return r.statuses;
	}

	// ── projects (admin) ───────────────────────────────────────────────────

	async createProject(prefix: string, name: string): Promise<Project[]> {
		const p = await this.req<Project, ProjectInput>('POST', '/v1/projects', { prefix, name });
		if (!this.projects.some((x) => x.id === p.id)) this.projects = [...this.projects, p].sort((a, b) => a.id - b.id);
		return this.projects;
	}

	async updateProject(id: number, patch: ProjectPatch): Promise<Project[]> {
		const cur = this.projects.find((p) => p.id === id);
		if (!cur) throw new ApiError('not_found', 'That project no longer exists.');
		const p = await this.req<Project, ProjectPatch>('PATCH', `/v1/projects/${cur.prefix}`, patch);
		this.projects = this.projects.map((x) => (x.id === id ? p : x));
		return this.projects;
	}

	async deleteProject(id: number): Promise<Project[]> {
		const cur = this.projects.find((p) => p.id === id);
		if (!cur) return this.projects;
		await this.req<void>('DELETE', `/v1/projects/${cur.prefix}`);
		this.projects = this.projects.filter((x) => x.id !== id);
		return this.projects;
	}

	async tokens(all: boolean): Promise<TokenInfo[]> {
		return (await this.req<TokensResponse>('GET', all ? '/v1/tokens?all=true' : '/v1/tokens')).tokens;
	}

	async mintToken(body: TokenRequest): Promise<TokenCreated> {
		return this.req<TokenCreated, TokenRequest>('POST', '/v1/tokens', body);
	}

	async revokeToken(id: string) {
		await this.req<void>('DELETE', `/v1/tokens/${encodeURIComponent(id)}`);
	}

	async rotateToken(id: string): Promise<TokenCreated> {
		return this.req<TokenCreated>('POST', `/v1/tokens/${encodeURIComponent(id)}/rotate`);
	}

	async ciPolicies(): Promise<CIPolicy[]> {
		return (await this.req<CIPoliciesResponse>('GET', '/v1/ci/policies')).policies;
	}

	async createCIPolicy(body: CIPolicyInput): Promise<CIPolicy> {
		return this.req<CIPolicy, CIPolicyInput>('POST', '/v1/ci/policies', body);
	}

	async deleteCIPolicy(id: string) {
		await this.req<void>('DELETE', `/v1/ci/policies/${encodeURIComponent(id)}`);
	}

	async hooks(): Promise<Hook[]> {
		return (await this.req<HooksResponse>('GET', '/v1/hooks')).hooks;
	}

	async createHook(body: HookCreateInput): Promise<HookCreated> {
		return this.req<HookCreated, HookCreateInput>('POST', '/v1/hooks', body);
	}

	async patchHook(id: string, body: HookPatch): Promise<Hook> {
		return this.req<Hook, HookPatch>('PATCH', `/v1/hooks/${encodeURIComponent(id)}`, body);
	}

	async resetHook(id: string): Promise<HookReset> {
		return this.req<HookReset>('POST', `/v1/hooks/${encodeURIComponent(id)}/reset`);
	}

	async rotateHookSecret(id: string): Promise<string> {
		return (await this.req<HookSecret>('POST', `/v1/hooks/${encodeURIComponent(id)}/secret`)).secret;
	}

	async deleteHook(id: string) {
		await this.req<void>('DELETE', `/v1/hooks/${encodeURIComponent(id)}`);
	}

	async identities(): Promise<Identity[]> {
		return (await this.req<IdentitiesResponse>('GET', '/v1/identities')).identities;
	}

	async invite(body: IdentityRequest): Promise<Identity> {
		return this.req<Identity, IdentityRequest>('POST', '/v1/identities', body);
	}

	async removeIdentity(id: string, transferTo?: string) {
		await this.req<void, RemoveRequest>('DELETE', `/v1/identities/${encodeURIComponent(id)}`, transferTo ? { transfer_to: transferTo } : undefined);
	}

	async passed(): Promise<PassedOutcomes> {
		const r = await this.req<AgentsPassed>('GET', '/v1/agents/passed');
		// The pairs name tickets by the server's internal number, as the
		// snapshot's rows do; the UI keys tickets by its own number for the id
		// (see $lib/ids), so resolve each through `ids`.
		const agents = (r.agents ?? []).map((a) => ({
			...a,
			passed: a.passed.flatMap(([n, id]) => {
				const ticket = r.ids?.[n];
				return ticket ? [[internId(ticket), id]] : [];
			})
		}));
		return { seq: r.seq, ...(agents.length ? { agents } : {}) };
	}

	async people(all: boolean): Promise<Person[]> {
		return (await this.req<PeopleResponse>('GET', all ? '/v1/people?all=true' : '/v1/people')).people;
	}

	async removeMember(principal: string, transferTo?: string): Promise<RemoveResult> {
		return this.req<RemoveResult, RemoveRequest>('DELETE', `/v1/members/${encodeURIComponent(principal)}`, transferTo ? { transfer_to: transferTo } : undefined);
	}

	async sessions(): Promise<SessionInfo[]> {
		return (await this.req<SessionsResponse>('GET', '/v1/sessions')).sessions;
	}

	async revokeSession(id: string) {
		await this.req<void>('DELETE', `/v1/sessions/${encodeURIComponent(id)}`);
	}

	async audit(cursor?: number): Promise<AuditResponse> {
		return this.req<AuditResponse>('GET', cursor ? `/v1/audit?cursor=${cursor}` : '/v1/audit');
	}

	async signOut() {
		await this.req<void>('DELETE', '/v1/session');
	}
}

/**
 * A JSON request: `Res` and `Body` are wire types from $lib/api/types (a Blob
 * body is sent raw, as a file upload). Errors arrive as the server's envelope
 * and are thrown as ApiError; a 401 is always `unauthorized`.
 */
async function req<Res, Body = never>(method: string, path: string, body?: Body, signal?: AbortSignal): Promise<Res> {
	let res: Response;
	try {
		res = await fetch(path, {
			method,
			credentials: 'same-origin',
			headers: body === undefined ? undefined : body instanceof Blob ? (body.type ? { 'Content-Type': body.type } : undefined) : { 'Content-Type': 'application/json' },
			body: body === undefined ? undefined : body instanceof Blob ? body : JSON.stringify(body),
			signal
		});
	} catch (e) {
		if (signal?.aborted) throw e; // the caller cancelled; not an outage
		throw new ApiError('unavailable', 'The server is unreachable.', 'Check that qt serve is running.');
	}
	if (res.status === 204) return undefined as Res;
	const data: unknown = await res.json().catch(() => ({}));
	if (!res.ok) {
		const e: Partial<ErrorEnvelope['error']> = (data as Partial<ErrorEnvelope>).error ?? {};
		const code = res.status === 401 ? 'unauthorized' : (e.code ?? `http_${res.status}`);
		throw new ApiError(code, e.message ?? res.statusText, e.hint, e.extra);
	}
	return data as Res;
}

/** Sign in with a token: the server starts a session and sets its cookie. */
export async function signIn(token: string): Promise<Me> {
	return req<Me, SessionRequest>('POST', '/v1/session', { token });
}

/** What the sign-in page can offer besides a token. */
export async function authMethods(): Promise<AuthMethods> {
	return req<AuthMethods>('GET', '/v1/auth/methods');
}

/** Who this browser is signed in as (`unauthorized` when it isn't). */
export async function whoAmI(): Promise<Me> {
	return req<Me>('GET', '/v1/me');
}

/** A pending CLI sign-in (qt auth login), by the code it shows. */
export async function deviceRequest(code: string): Promise<DeviceInfo> {
	return req<DeviceInfo>('GET', `/v1/auth/device/${encodeURIComponent(code)}`);
}

/** Approve a CLI sign-in: its next poll gets a token of `scope`, as you. */
export async function approveDevice(code: string, scope: DeviceApproveRequest['scope']): Promise<void> {
	return req<void, DeviceApproveRequest>('POST', `/v1/auth/device/${encodeURIComponent(code)}/approve`, { scope });
}

export async function denyDevice(code: string): Promise<void> {
	return req<void, Record<string, never>>('POST', `/v1/auth/device/${encodeURIComponent(code)}/deny`, {});
}

/** An MCP client's authorization request (its query string, as /oauth/authorize received it). */
export async function oauthRequest(query: string): Promise<OAuthRequest> {
	return req<OAuthRequest>('GET', `/v1/oauth/authorize?${query}`);
}

/** Approve or deny an authorization request; returns where to send the browser. */
export async function decideOAuth(query: string, approve: boolean, access: OAuthDecision['access']): Promise<OAuthRedirect> {
	return req<OAuthRedirect, OAuthDecision>('POST', '/v1/oauth/authorize', { request: query, approve, access });
}
