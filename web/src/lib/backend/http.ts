import {
	ApiError,
	fmtId,
	parseId,
	type Change,
	type Comment,
	type EventType,
	type Label,
	type Snapshot,
	type Status,
	type Ticket,
	type TicketPatch
} from '$lib/types';
import type { Backend, Subscriber } from './transport';

/*
 * The real backend: REST for reads and writes, a WebSocket for the live
 * stream (`qt serve` /v1/snapshot + /v1/ws). Server events are diffs; this
 * class keeps a shadow copy of every ticket and folds each event into it, so
 * the store always receives full post-images (the Change contract).
 */

/** One event as the server sends it (model.Event). */
interface ServerEvent {
	seq: number;
	ts: string;
	actor: string;
	type: EventType;
	id?: string;
	data?: Record<string, unknown>;
}

interface BoardRow {
	n: number;
	title: string;
	status_id: number;
	priority: number;
	assignee?: string;
	labels?: string[];
	parent?: number;
	depends_on?: number[];
	version: number;
	created_at: string;
	updated_at: string;
	lease?: { holder: string; status_id: number; acquired_at: string; expires_at: string };
}

interface SnapshotResponse {
	seq: number;
	statuses: Status[];
	labels: string[];
	tickets: BoardRow[];
	me: { principal: string; workspace: string; scope: Snapshot['scope'] };
	workspace_name: string;
	lease_ttl: number;
}

type Frame =
	| { type: 'hello'; cursor: number }
	| { type: 'events'; events: ServerEvent[] }
	| { type: 'reset' | 'error'; message: string };

const RESET_CLOSE = 4410;
const UNAUTHORIZED_CLOSE = 4401;

export class HttpBackend implements Backend {
	private tickets = new Map<number, Ticket>();
	private statuses: Status[] = [];
	private labelIds = new Map<string, number>();
	private freshLabels: Label[] = [];
	private me = '';
	private cursor = 0;
	private cursorTs = '';

	// ── requests ───────────────────────────────────────────────────────────

	private async req<T>(method: string, path: string, body?: unknown): Promise<T> {
		let res: Response;
		try {
			res = await fetch(path, {
				method,
				credentials: 'same-origin',
				headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
				body: body === undefined ? undefined : JSON.stringify(body)
			});
		} catch {
			throw new ApiError('unavailable', 'The server is unreachable.', 'Check that qt serve is running.');
		}
		if (res.status === 204) return undefined as T;
		const data = await res.json().catch(() => ({}));
		if (!res.ok) {
			const e = (data as { error?: { code?: string; message?: string; hint?: string } }).error ?? {};
			throw new ApiError(e.code ?? `http_${res.status}`, e.message ?? res.statusText, e.hint);
		}
		return data as T;
	}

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
		// Ordered by name so chips read area:…, kind:…, risk:… consistently.
		return names
			.map(String)
			.sort()
			.map((n) => this.label(n));
	}

	private statusName(id: number) {
		return this.statuses.find((s) => s.id === id)?.name;
	}

	private statusId(name: unknown) {
		return this.statuses.find((s) => s.name === name)?.id;
	}

	// ── snapshot ───────────────────────────────────────────────────────────

	async load(): Promise<Snapshot> {
		const s = await this.req<SnapshotResponse>('GET', '/v1/snapshot');
		this.tickets.clear();
		this.freshLabels = [];
		this.statuses = s.statuses;
		this.me = s.me.principal;
		// labelIds survives reloads: a name keeps its id, so ids the store
		// holds (an active label filter) still mean the same label after a reset.
		const labels = s.labels.map((name) => ({ id: this.label(name), name }));
		for (const r of s.tickets) {
			this.tickets.set(r.n, {
				n: r.n,
				title: r.title,
				status_id: r.status_id,
				priority: r.priority,
				assignee: r.assignee || undefined,
				labels: this.labelList(r.labels),
				parent: r.parent || undefined,
				depends_on: r.depends_on?.length ? r.depends_on : undefined,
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
			workspace: s.workspace_name,
			leaseTtl: s.lease_ttl * 1000,
			statuses: s.statuses,
			labels,
			tickets: [...this.tickets.values()]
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
				const f = JSON.parse(m.data as string) as Frame;
				if (f.type === 'hello') {
					greeted = true;
					attempt = 0;
					sub.onLink('live');
				} else if (f.type === 'events') {
					const out: Change[] = [];
					for (const e of f.events) {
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
						await this.req('GET', '/v1/me');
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
		const n = parseId(e.id);
		const base = { seq: e.seq, ts: e.ts, actor: e.actor, type: e.type };
		const cur = n ? this.tickets.get(n) : undefined;

		switch (e.type) {
			case 'ticket.created': {
				const t = this.patchTicket({ n: n!, title: '', status_id: 0, priority: 2, version: 0, created_at: e.ts, updated_at: e.ts }, d, e.ts);
				this.tickets.set(t.n, t);
				return { ...base, ticket: t, summary: 'created' };
			}
			case 'ticket.updated': {
				if (!cur) return null;
				const summary = this.describe(cur, d);
				const t = this.patchTicket(cur, d, e.ts);
				this.tickets.set(t.n, t);
				return { ...base, ticket: t, summary };
			}
			case 'lease.acquired': {
				if (!cur) return null;
				const t = { ...cur, lease: { holder: String(d.holder), status_id: Number(d.status_id ?? cur.status_id), acquired_at: e.ts, expires_at: String(d.expires_at) } };
				this.tickets.set(t.n, t);
				return { ...base, ticket: t, summary: 'claimed' };
			}
			case 'lease.renewed': {
				if (!cur?.lease) return null;
				const t = { ...cur, lease: { ...cur.lease, expires_at: String(d.expires_at) } };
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
			case 'comment.added':
				if (!n) return null;
				return { ...base, comment: { id: Number(d.comment), author: e.actor, body: String(d.body ?? ''), created_at: e.ts, n }, summary: 'commented' };
			case 'statuses.set':
				this.statuses = (d.statuses as Status[]) ?? this.statuses;
				return { ...base, statuses: this.statuses, summary: 'changed statuses' };
			case 'labels.created':
				for (const name of (d.labels as string[]) ?? []) this.label(name);
				return null; // announced with the batch (freshLabels)
			default:
				return null;
		}
	}

	/** Apply a create field map or an update diff (internal/engine diffMap). */
	private patchTicket(cur: Ticket, d: Record<string, unknown>, ts: string): Ticket {
		const t: Ticket = { ...cur, updated_at: ts };
		if ('title' in d) t.title = String(d.title);
		if ('body' in d) t.body = (d.body as string) || undefined;
		if ('priority' in d) t.priority = Number(d.priority);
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
	private describe(cur: Ticket, d: Record<string, unknown>): string {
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
		if ('parent' in d) bits.push('changed parent');
		return bits.join(', ') || 'updated';
	}

	// ── reads ──────────────────────────────────────────────────────────────

	async body(n: number): Promise<string> {
		const v = await this.req<{ body?: string; version?: number }>('GET', `/v1/tickets/${fmtId(n)}?fields=body,version`);
		const cur = this.tickets.get(n);
		if (cur && v.version === cur.version) this.tickets.set(n, { ...cur, body: v.body || undefined });
		return v.body ?? '';
	}

	async comments(n: number): Promise<Comment[]> {
		const r = await this.req<{ comments: Comment[] }>('GET', `/v1/tickets/${fmtId(n)}/comments`);
		return r.comments ?? [];
	}

	/** A ticket's events, newest first, with summaries rebuilt by replaying them. */
	async history(n: number): Promise<Change[]> {
		const r = await this.req<{ events: ServerEvent[] }>('GET', `/v1/tickets/${fmtId(n)}/history?limit=500`);
		let t: Ticket = { n, title: '', status_id: 0, priority: 2, version: 0, created_at: '', updated_at: '' };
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
					summary = 'commented';
					break;
				default:
					summary = e.type;
			}
			out.push({ seq: e.seq, ts: e.ts, actor: e.actor, type: e.type, summary });
		}
		return out.reverse();
	}

	// ── writes ─────────────────────────────────────────────────────────────

	private wire(p: TicketPatch): Record<string, unknown> {
		const out: Record<string, unknown> = {};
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
		const r = await this.req<{ id: string; version: number }>('POST', '/v1/tickets', this.wire(fields));
		const n = parseId(r.id)!;
		const now = new Date().toISOString();
		const t = this.tickets.get(n) ?? {
			n,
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
		const r = await this.req<{ version: number; changed?: Record<string, unknown> }>('PATCH', `/v1/tickets/${fmtId(n)}`, {
			if_version: ifVersion,
			...this.wire(patch)
		});
		const cur = this.tickets.get(n);
		if (!cur) throw new ApiError('not_found', `${fmtId(n)} no longer exists.`);
		if (r.version <= cur.version) return cur; // no-op, or the event got here first
		const t = this.patchTicket(cur, { ...(r.changed ?? {}), version: r.version }, new Date().toISOString());
		this.tickets.set(n, t);
		return t;
	}

	async release(n: number): Promise<Ticket> {
		await this.req('POST', `/v1/tickets/${fmtId(n)}/release`);
		const cur = this.tickets.get(n)!;
		const t = { ...cur, lease: undefined };
		this.tickets.set(n, t);
		return t;
	}

	async addComment(n: number, body: string): Promise<Comment> {
		const r = await this.req<{ comment: number }>('POST', `/v1/tickets/${fmtId(n)}/comments`, { body });
		return { id: r.comment, author: this.me, body: body.trim(), created_at: new Date().toISOString() };
	}

	async putStatuses(next: Status[]): Promise<Status[]> {
		const r = await this.req<{ statuses: Status[] }>('PUT', '/v1/statuses', {
			statuses: next.map((s) => ({ id: s.id || undefined, name: s.name.trim(), category: s.category, position: s.position, satisfies_deps: !!s.satisfies_deps }))
		});
		this.statuses = r.statuses;
		return r.statuses;
	}

	async signOut() {
		await this.req('DELETE', '/v1/session');
	}
}

/** Exchange a token for the session cookie. */
export async function signIn(token: string) {
	const res = await fetch('/v1/session', {
		method: 'POST',
		credentials: 'same-origin',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ token })
	});
	if (!res.ok) {
		const e = ((await res.json().catch(() => ({}))) as { error?: { code?: string; message?: string } }).error;
		throw new ApiError(res.status === 401 ? 'unauthorized' : (e?.code ?? `http_${res.status}`), e?.message ?? res.statusText);
	}
}
