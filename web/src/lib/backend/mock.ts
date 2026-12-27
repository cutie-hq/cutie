import {
	ApiError,
	fmtId,
	internId,
	type Attachment,
	type Link,
	type Change,
	type Comment,
	type Label,
	type Priority,
	type Project,
	type Scope,
	type Snapshot,
	type Status,
	type Ticket,
	type TicketPatch,
	type CIPolicy,
	type CIPolicyInput,
	type Hook,
	type HookCreateInput,
	type HookCreated,
	type HookPatch,
	type HookReset,
	type Identity,
	type IdentityRequest,
	type Person,
	type RemoveResult,
	type SessionInfo,
	type AuditEntry,
	type AuditResponse,
	type TokenCreated,
	type TokenInfo,
	type TokenRequest,
	type PassedOutcomes
} from '$lib/types';
import { AVATARS } from '$lib/avatars';
import type { Backend, Subscriber } from './transport';

/*
 * An in-browser stand-in for `qt serve`. It follows the engine's rules
 * (internal/engine) so the UI cannot drift from the real semantics:
 * claim order is priority then age; a status change releases the lease;
 * deps are satisfied by done/cancelled or a `satisfies_deps` status; writes are
 * compare-and-set on `version`. A small simulator plays agents working the
 * queue so the board is alive.
 */

function mulberry32(seed: number) {
	return () => {
		seed |= 0;
		seed = (seed + 0x6d2b79f5) | 0;
		let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
		t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
		return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
	};
}

const DEFAULT_STATUSES: Status[] = [
	{ id: 1, name: 'backlog', category: 'todo', position: 0 },
	{ id: 2, name: 'todo', category: 'todo', position: 1 },
	{ id: 3, name: 'in_progress', category: 'active', position: 0 },
	{ id: 4, name: 'in_review', category: 'active', position: 1 },
	{ id: 5, name: 'done', category: 'done', position: 0 },
	{ id: 6, name: 'cancelled', category: 'cancelled', position: 0 }
];

const AREAS: Record<string, string[]> = {
	api: ['ticket PATCH handler', 'batch endpoint', 'If-Match parsing', 'error envelope', 'field projection', 'idempotency replay', 'changes long-poll', 'rate limiter', 'CAS conflict response', 'pagination cursor'],
	engine: ['claim_next ordering', 'lease expiry heap', 'dependency counter', 'undo journal', 'label dictionary', 'status transitions', 'container readiness', 'plan waves', 'critical path', 'roaring index rebuild'],
	sync: ['replica cache', 'cursor reset handling', 'JSONL truncation', 'SSE reconnect', 'watch hub ring', 'backfill query', 'since_ts validation', 'replayer', 'long-poll wakeups', 'eviction wakeup'],
	cli: ['qt ls output', 'qt claim flags', 'config file loading', 'JSON output mode', 'qt batch -f', 'shell completions', 'qt watch formatting', 'token prompt', 'qt plan tree', 'exit codes'],
	mcp: ['tool descriptions', 'wait_for_changes', 'session binding', 'claim_next tool', 'result truncation', 'label hints', 'batch tool schema', 'error mapping', 'streamable HTTP transport', 'vocabulary resource'],
	auth: ['token hashing', 'scope checks', 'token rotation', 'create-token command', 'allowed_cidrs', 'token expiry', 'audit actor names', 'workspace isolation', 'bearer parsing', 'revocation'],
	deploy: ['OpenTofu VM module', 'snapshot lifecycle rules', 'cloud-init unit', 'Docker image size', 'backup verification', 'WAL checkpointing', 'metrics endpoint', 'pprof opt-in', 'log rotation', 'restore runbook'],
	web: ['board drag and drop', 'list virtualisation', 'lease bar timing', 'ticket sheet', 'command palette', 'dark theme', 'keyboard shortcuts', 'label picker', 'status settings', 'live indicator']
};

/** Epic titles; {A} is an area. */
const EPICS = ['{A} hardening', '{A} v2', 'Faster {A}', '{A} cleanup', 'Observability for {A}', 'Rework {A}', '{A} for agents', '{A} at 20k tickets'];

const KINDS: Record<string, string[]> = {
	bug: ['{O} drops events after reconnect', '{O} returns 500 on an empty body', 'Race in {O} under -race', '{O} leaks goroutines on shutdown', '{O} ignores context cancellation', 'Off-by-one in {O}', '{O} panics on a negative cursor', '{O} double-counts after restart'],
	feature: ['Add filtering to {O}', 'Support {O} in batch', 'Expose {O} over MCP', 'Add metrics for {O}', 'Make {O} configurable', 'Show {O} in the CLI'],
	chore: ['Refactor {O}', 'Clean up {O} tests', 'Rename fields in {O}', 'Remove dead code in {O}'],
	perf: ['Speed up {O}', 'Cut allocations in {O}', 'Benchmark {O} at 20k tickets', 'Avoid lock contention in {O}'],
	docs: ['Document {O}', 'Write a runbook for {O}', 'Update design.md for {O}']
};

const CONTEXTS = [
	'running the chaos harness with kill -9 faults',
	'load testing 64 concurrent agents',
	'reviewing the replica after a restore',
	'an agent retried the same write three times',
	'the overnight backfill job',
	'triaging a report from the review agents'
];
const ACCEPTS = [
	'Done when the chaos run reports zero lost acks.',
	'Done when a regression test covers it and `make test` passes with -race.',
	'Done when p99 stays under 2 ms at 20k tickets.',
	'Done when `qt admin verify` matches projections to the event log.',
	'Done when the behaviour is documented in docs/design.md.'
];

const HUMANS = ['brendan', 'maya', 'jon'];

interface Agent {
	name: string;
	role: 'impl' | 'review';
	n?: number;
	nextAt: number;
	workUntil: number;
	crashed: boolean;
}


const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const iso = (ms = Date.now()) => new Date(ms).toISOString();
// Leave code identifiers (qt ..., snake_case) as written.
const cap = (s: string) => (/^(qt |\w+_\w+)/.test(s) ? s : s.charAt(0).toUpperCase() + s.slice(1));

export class MockBackend implements Backend {
	readonly me = 'brendan';
	readonly scope: Scope = 'admin';
	readonly workspace = 'Platform';
	private rnd = mulberry32(20261106);

	private statuses: Status[] = DEFAULT_STATUSES.map((s) => ({ ...s }));
	private projects: Project[] = [
		{ id: 1, prefix: 'PLAT', name: 'Platform' },
		{ id: 2, prefix: 'OPS', name: 'Operations' }
	];
	/** Each project's next ticket number; numbers are never reused. */
	private nextNum = new Map<number, number>();
	private labels: Label[] = [];
	private labelId = new Map<string, number>();
	private tickets = new Map<number, Ticket>();
	private comments_ = new Map<number, Comment[]>();
	private hist = new Map<number, Change[]>();
	private seq = 0;
	private nextComment = 1;
	/** Attachments with an object URL standing in for the blob store. */
	private attachments_ = new Map<number, (Attachment & { url: string })[]>();
	private nextAttachment = 1;

	private listeners = new Set<Subscriber>();
	private outbox: Change[] = [];
	private flushTimer: ReturnType<typeof setTimeout> | null = null;
	private offline = false;

	// simulator
	speed = 1;
	paused = false;
	private pausedAt = 0;
	private agents: Agent[] = [
		{ name: 'impl-ada', role: 'impl', nextAt: 0, workUntil: 0, crashed: false },
		{ name: 'impl-bo', role: 'impl', nextAt: 0, workUntil: 0, crashed: false },
		{ name: 'impl-cy', role: 'impl', nextAt: 0, workUntil: 0, crashed: false },
		{ name: 'impl-dee', role: 'impl', nextAt: 0, workUntil: 0, crashed: false },
		{ name: 'review-eli', role: 'review', nextAt: 0, workUntil: 0, crashed: false },
		{ name: 'review-fay', role: 'review', nextAt: 0, workUntil: 0, crashed: false }
	];
	/**
	 * A commander-style agent (T-187): it holds a lease on every ticket it
	 * drives, usually about 5 and now and then 15-20, and moves them on with
	 * hold, as a commander session does.
	 */
	private commander = { name: 'commander', target: 5, nextAt: 0, surgeUntil: 0 };
	private triageAt = 0;
	private timer: ReturnType<typeof setInterval> | null = null;
	/** Current members' principals, sorted: the humans, the agents (the commander too) and ci-bot. */
	private members: string[] = [...new Set([...HUMANS, ...this.agents.map((a) => a.name), this.commander.name, 'ci-bot'])].sort();
	/** Removed members: still named on history, never newly assigned. */
	private former = new Set<string>();
	/** Each lease holder's avatar, given on its first lease (T-191); the simulated agents have no token names. */
	private avatars = new Map<string, number>();
	/** Display names the identity provider would supply (T-130). */
	private names: Record<string, string> = { brendan: 'Brendan S.', maya: 'Maya Okafor', jon: 'Jon Park' };

	constructor(count = 5000) {
		this.seed(count);
	}

	// ── Backend ────────────────────────────────────────────────────────────

	async load(): Promise<Snapshot> {
		await sleep(60);
		return {
			seq: this.seq,
			me: this.me,
			scope: this.scope,
			canMint: true,
			local: false,
			workspace: this.workspace,
			// The UI's own build: the demo shows its release (T-259), and dev:mock stays 'dev'.
			version: __CUTIE_VERSION__,
			projects: this.projects.map((p) => ({ ...p })),
			statuses: this.statuses.map((s) => ({ ...s })),
			labels: [...this.labels],
			members: [...this.members],
			agents: [...this.avatars].map(([principal, avatar]) => ({ principal, avatar })),
			tickets: [...this.tickets.values()],
			readyStatusId: this.statuses.find((s) => s.name === 'todo')?.id ?? 0
		};
	}

	/** Its tickets' numbers are already the UI's. */
	async passed(): Promise<PassedOutcomes> {
		await sleep(40);
		const agents = [...this.passedBy()].sort(([a], [b]) => (a < b ? -1 : 1)).map(([principal, passed]) => ({ principal, passed }));
		return { seq: this.seq, ...(agents.length ? { agents } : {}) };
	}

	/** Each author's passed outcomes (T-203), as the engine sends them: [ticket n, comment id] for every live passed outcome comment, so a deleted comment or ticket drops out. */
	private passedBy() {
		const out = new Map<string, number[][]>();
		for (const [n, cs] of this.comments_)
			for (const c of cs) {
				if (c.outcome !== 'passed') continue;
				const ps = out.get(c.author);
				if (ps) ps.push([n, c.id]);
				else out.set(c.author, [[n, c.id]]);
			}
		for (const ps of out.values()) ps.sort((a, b) => a[1] - b[1]);
		return out;
	}

	subscribe(_since: number, sub: Subscriber) {
		this.listeners.add(sub);
		sub.onLink('connecting');
		setTimeout(() => {
			sub.onLink('live');
			this.startSim();
		}, 250);
		return () => {
			this.listeners.delete(sub);
			if (this.listeners.size === 0) this.stopSim();
		};
	}

	async body(n: number): Promise<string> {
		return this.must(n).body ?? '';
	}

	/** The server's search cap: more matches than this is refused as too_broad. Lower it to exercise that path. */
	searchCap = 10000;

	/** The server's search, minus stemming: every query word prefixes a word of title, body or a comment (the server also matches each word's stem family). */
	async search(text: string): Promise<number[]> {
		await sleep(40);
		const words = (s: string) => s.toLowerCase().match(/[\p{L}\p{N}]+/gu) ?? [];
		const want = words(text);
		if (!want.length) return [];
		const out: number[] = [];
		for (const t of this.tickets.values()) {
			const cs = this.comments_.get(t.n) ?? [];
			const have = words(`${t.title} ${t.body ?? ''} ${cs.map((c) => c.body).join(' ')}`);
			if (want.every((w) => have.some((h) => h.startsWith(w)))) out.push(t.n);
		}
		if (out.length > this.searchCap)
			throw new ApiError('too_broad', `search matches over ${this.searchCap} tickets`, 'add words or a longer prefix');
		return out;
	}

	async signOut() {}

	// ── access: tokens, people, sessions (in memory) ──────────────────────

	private accessTokens: TokenInfo[] = [
		{ id: 'a1b2c3d4e5f6', principal: 'brendan', scope: 'write', owner: 'brendan', name: 'claude-code', created_at: new Date(Date.now() - 864e5 * 3).toISOString() },
		{ id: '0f9e8d7c6b5a', principal: 'ci-bot', scope: 'write', owner: 'brendan', name: 'gitlab ci', created_at: new Date(Date.now() - 864e5 * 9).toISOString() },
		{ id: '9a8b7c6d5e4f', principal: 'brendan', scope: 'admin', created_at: new Date(Date.now() - 864e5 * 30).toISOString() }
	];
	private invites: Identity[] = [
		{ id: 'idn_brendan', email: 'brendan@example.com', principal: 'brendan', scope: 'admin', created_at: new Date(Date.now() - 864e5 * 30).toISOString(), bound_at: new Date(Date.now() - 864e5 * 29).toISOString() }
	];
	private browserSessions: SessionInfo[] = [
		{ id: 'c0ffee000001', principal: 'brendan', scope: 'admin', method: 'oidc', created_at: new Date(Date.now() - 36e5).toISOString(), last_seen_at: new Date().toISOString(), expires_at: new Date(Date.now() + 864e5 * 30).toISOString(), current: true }
	];
	private hex = (n: number) => Array.from({ length: n }, () => Math.floor(this.rnd() * 16).toString(16)).join('');

	async tokens(all: boolean): Promise<TokenInfo[]> {
		await this.latency();
		return this.accessTokens.filter((t) => all || t.owner === this.me).map((t) => ({ ...t }));
	}

	async mintToken(req: TokenRequest): Promise<TokenCreated> {
		await this.latency();
		const info: TokenInfo = { id: this.hex(12), principal: req.principal || this.me, scope: req.scope, owner: this.me, name: req.name || undefined, created_at: new Date().toISOString() };
		this.accessTokens.push(info);
		return { token: 'cutie_mock' + this.hex(40), info: { ...info } };
	}

	async revokeToken(id: string) {
		await this.latency();
		const t = this.accessTokens.find((x) => x.id === id && !x.revoked_at);
		if (!t) throw new ApiError('not_found', `no active token "${id}"`);
		const before = this.credentialed();
		t.revoked_at = new Date().toISOString();
		this.sweep(before);
	}

	async rotateToken(id: string): Promise<TokenCreated> {
		await this.latency();
		const t = this.accessTokens.find((x) => x.id === id && !x.revoked_at);
		if (!t) throw new ApiError('not_found', `no active token "${id}"`);
		t.revoked_at = new Date().toISOString();
		const info: TokenInfo = { ...t, id: this.hex(12), created_at: new Date().toISOString(), revoked_at: undefined };
		this.accessTokens.push(info);
		return { token: 'cutie_mock' + this.hex(40), info: { ...info } };
	}

	private policies: CIPolicy[] = [
		{
			id: 'pol_' + 'gitlab0001',
			issuer: 'https://gitlab.com',
			audience: 'https://cutie.example.ca',
			subject: 'project_path:acme/cutie:ref_type:branch:ref:main',
			scope: 'write',
			principal: 'ci-bot',
			created_by: 'brendan',
			created_at: new Date(Date.now() - 864e5 * 3).toISOString()
		}
	];

	async ciPolicies(): Promise<CIPolicy[]> {
		await this.latency();
		return this.policies.map((p) => ({ ...p }));
	}

	async createCIPolicy(req: CIPolicyInput): Promise<CIPolicy> {
		await this.latency();
		if (!req.subject.trim() || !req.principal.trim()) throw new ApiError('invalid', 'subject and principal are required');
		const p: CIPolicy = { ...req, id: 'pol_' + this.hex(10), created_by: this.me, created_at: new Date().toISOString() };
		this.policies.push(p);
		this.setMember(req.principal, true);
		return { ...p };
	}

	async deleteCIPolicy(id: string) {
		await this.latency();
		if (!this.policies.some((p) => p.id === id)) throw new ApiError('not_found', `no CI policy "${id}"`);
		const before = this.credentialed();
		this.policies = this.policies.filter((p) => p.id !== id);
		this.sweep(before);
	}

	// ── webhooks (in memory; nothing is delivered) ────────────────────────

	private hookList: Hook[] = [
		{ id: 'hk_slack01', dest: 'https://hooks.slack.com', state: 'enabled', cursor: 0, created_by: 'brendan', created_at: new Date(Date.now() - 864e5 * 6).toISOString() },
		{
			id: 'hk_ci00002',
			dest: 'https://ci.acme.dev',
			filter: { types: ['ticket', 'comment'], project: 'PLAT', exclude_actors: ['triage-bot'] },
			state: 'failing',
			cursor: 0,
			lag: 1204,
			last_error: '502 Bad Gateway',
			failing_since: new Date(Date.now() - 36e5 * 2).toISOString(),
			created_by: 'brendan',
			created_at: new Date(Date.now() - 864e5 * 2).toISOString()
		},
		{ id: 'hk_n8n0003', dest: 'https://n8n.acme.dev', filter: { types: ['lease'] }, state: 'disabled', cursor: 0, created_by: 'brendan', created_at: new Date(Date.now() - 864e5 * 9).toISOString() }
	];

	async hooks(): Promise<Hook[]> {
		await this.latency();
		return this.hookList.map((h) => ({ ...h }));
	}

	async createHook(req: HookCreateInput): Promise<HookCreated> {
		await this.latency();
		let dest: string;
		try {
			dest = new URL(req.url).origin;
		} catch {
			throw new ApiError('invalid', `url "${req.url}" is not a URL`);
		}
		const h: Hook = { id: 'hk_' + this.hex(8), dest, filter: req.filter, state: 'enabled', cursor: 0, created_by: this.me, created_at: new Date().toISOString() };
		this.hookList.push(h);
		return { ...h, url: req.url, secret: 'whsec_mock' + this.hex(32) };
	}

	private hook(id: string): Hook {
		const h = this.hookList.find((x) => x.id === id);
		if (!h) throw new ApiError('not_found', `no hook "${id}"`);
		return h;
	}

	async patchHook(id: string, patch: HookPatch): Promise<Hook> {
		await this.latency();
		const h = this.hook(id);
		if (patch.url) h.dest = new URL(patch.url).origin;
		if (patch.filter) h.filter = patch.filter;
		if (patch.enabled !== undefined) {
			h.state = patch.enabled ? 'enabled' : 'disabled';
			if (patch.enabled) h.lag = undefined;
			h.last_error = undefined;
			h.failing_since = undefined;
		}
		return { ...h };
	}

	async resetHook(id: string): Promise<HookReset> {
		await this.latency();
		const h = this.hook(id);
		const from = h.cursor;
		h.cursor += h.lag ?? 0;
		h.lag = undefined;
		h.state = 'enabled';
		h.last_error = undefined;
		h.failing_since = undefined;
		return { from, cursor: h.cursor };
	}

	async rotateHookSecret(id: string): Promise<string> {
		await this.latency();
		this.hook(id);
		return 'whsec_mock' + this.hex(32);
	}

	async deleteHook(id: string) {
		await this.latency();
		this.hook(id);
		this.hookList = this.hookList.filter((h) => h.id !== id);
	}

	async identities(): Promise<Identity[]> {
		await this.latency();
		return this.invites.map((p) => ({ ...p }));
	}

	async invite(req: IdentityRequest): Promise<Identity> {
		await this.latency();
		const email = req.email.trim().toLowerCase();
		if (this.invites.some((p) => p.email === email)) throw new ApiError('invalid', `${email} is already invited`);
		const id: Identity = { id: 'idn_' + this.hex(8), email, principal: req.principal, scope: req.scope, created_at: new Date().toISOString() };
		this.invites.push(id);
		this.setMember(req.principal, true);
		return { ...id };
	}

	async removeIdentity(id: string, transferTo?: string) {
		await this.latency();
		const p = this.invites.find((x) => x.id === id);
		if (!p) throw new ApiError('not_found', `no identity "${id}"`);
		this.leave(p.principal, transferTo);
	}

	async people(all: boolean): Promise<Person[]> {
		await this.latency();
		const email = (p: string) => this.invites.find((i) => i.principal === p)?.email;
		const row = (p: string, former: boolean): Person => ({ principal: p, name: this.names[p], email: email(p), ...(former ? { former } : {}) });
		const out = this.members.map((p) => row(p, false));
		if (all) out.push(...[...this.former].map((p) => row(p, true)));
		return out.sort((a, b) => a.principal.localeCompare(b.principal));
	}

	async removeMember(principal: string, transferTo?: string): Promise<RemoveResult> {
		await this.latency();
		return this.leave(principal, transferTo);
	}

	/**
	 * The server's removal: a bad target is refused first; then credentials go, member.removed, open tickets unassigned
	 * (or handed to `to`), leases released, and any service principal its tokens' revocation left with no credential leaves too.
	 */
	private leave(principal: string, to?: string): RemoveResult {
		if (principal === this.me) throw new ApiError('forbidden', "you can't remove yourself", 'another admin removes you');
		const target = to === 'me' ? this.me : to?.trim();
		if (target && target === principal) throw new ApiError('unknown_assignee', `${target} is the member being removed`);
		if (target) this.assignee(this.me, target);
		// A target whose only tokens are ones the leaver minted would leave with them: refused before anything changes.
		const kept = this.accessTokens.filter((t) => t.principal === target && !t.revoked_at);
		if (target && target !== this.me && !this.invites.some((x) => x.principal === target) && kept.length && kept.every((t) => t.owner === principal))
			throw new ApiError('unknown_assignee', `${target} has no credential left once ${principal} is removed, so it leaves too`);
		const before = this.credentialed();
		const now = new Date().toISOString();
		this.invites = this.invites.filter((x) => x.principal !== principal);
		for (const t of this.accessTokens) if ((t.owner === principal || t.principal === principal) && !t.revoked_at) t.revoked_at = now;
		this.browserSessions = this.browserSessions.filter((s) => s.principal !== principal);
		const res = this.members.includes(principal) ? this.drop(principal, target) : {};
		this.sweep(before);
		return res;
	}

	/** Who holds a credential: an invite or an unrevoked token (the simulator has no CI trust policies). */
	private credentialed(): Set<string> {
		return new Set([
			...this.invites.map((x) => x.principal),
			...this.accessTokens.filter((t) => !t.revoked_at).map((t) => t.principal),
			...this.policies.map((p) => p.principal)
		]);
	}

	/** The server's sweep after a revoke: a member it left with no credential leaves, unassigned; never me. */
	private sweep(before: Set<string>) {
		const now = this.credentialed();
		for (const p of before) if (p !== this.me && !now.has(p) && this.members.includes(p)) this.drop(p);
	}

	/** member.removed for a current member: open tickets unassigned (or handed to `target`), leases released. */
	private drop(principal: string, target?: string): RemoveResult {
		this.setMember(principal, false);
		const res: RemoveResult = { removed: true };
		const moved: string[] = [];
		for (const t of [...this.tickets.values()].sort((a, b) => a.n - b.n)) {
			const cat = this.status(t.status_id)?.category;
			if (t.assignee === principal && (cat === 'todo' || cat === 'active')) {
				this.applyUpdate(this.me, t.n, { assignee: target || '-' });
				moved.push(fmtId(t.n));
			}
		}
		if (moved.length) res[target ? 'transferred' : 'unassigned'] = moved;
		const released: string[] = [];
		for (const t of [...this.tickets.values()]) {
			if (t.lease?.holder === principal) {
				this.dropLease(this.me, this.tickets.get(t.n)!, 'lease.released');
				released.push(fmtId(t.n));
			}
		}
		if (released.length) res.released = released;
		return res;
	}

	/** An assignee a write sets: me is the actor; anyone else must be a current member (the server's unknown_assignee). */
	private assignee(actor: string, who: string | undefined, cur?: string): string | undefined {
		const name = who === 'me' ? actor : who?.trim();
		if (!name || name === '-' || name === cur || this.members.includes(name)) return name && name !== '-' ? name : undefined;
		if (this.former.has(name)) throw new ApiError('unknown_assignee', `${name} is no longer a member of this workspace`, 'GET /v1/people lists members');
		throw new ApiError('unknown_assignee', `no member named "${name}" in this workspace`, 'GET /v1/people lists members');
	}

	/** Join or leave, as member.added / member.removed (removal also unassigns open tickets on the server). */
	private setMember(principal: string, current: boolean) {
		if (this.members.includes(principal) === current) return;
		const rest = this.members.filter((m) => m !== principal);
		this.members = current ? [...rest, principal].sort() : rest;
		if (current) this.former.delete(principal);
		else this.former.add(principal);
		this.emit({ actor: this.me, type: current ? 'member.added' : 'member.removed', members: [...this.members], summary: (current ? 'added ' : 'removed ') + principal });
	}

	async sessions(): Promise<SessionInfo[]> {
		await this.latency();
		return this.browserSessions.map((s) => ({ ...s }));
	}

	async revokeSession(id: string) {
		await this.latency();
		this.browserSessions = this.browserSessions.filter((s) => s.id !== id);
	}

	private auditLog: AuditEntry[] = [
		{ seq: 4, at: new Date(Date.now() - 36e5).toISOString(), actor: 'brendan', via: 'session:5e55a0b1c2d3', action: 'token.revoked', target: '7c6b5a4f3e2d' },
		{ seq: 3, at: new Date(Date.now() - 864e5 * 3).toISOString(), actor: 'brendan', via: 'session:5e55a0b1c2d3', action: 'token.minted', target: 'a1b2c3d4e5f6', detail: { principal: 'brendan', scope: 'write', owner: 'brendan', name: 'claude-code' } },
		{ seq: 2, at: new Date(Date.now() - 864e5 * 9).toISOString(), actor: 'brendan', via: 'session:5e55a0b1c2d3', action: 'ci_policy.added', target: 'cp_gitlab', detail: { issuer: 'https://gitlab.com', subject: 'project_path:team/*:ref_type:branch:ref:main', principal: 'ci-bot', scope: 'write' } },
		{ seq: 1, at: new Date(Date.now() - 864e5 * 30).toISOString(), via: 'qt admin', action: 'token.minted', target: '9a8b7c6d5e4f', detail: { principal: 'brendan', scope: 'admin' } }
	];

	async audit(cursor?: number): Promise<AuditResponse> {
		await this.latency();
		return { entries: this.auditLog.filter((e) => !cursor || e.seq < cursor) };
	}

	async create(fields: TicketPatch & { title: string }): Promise<Ticket> {
		await this.latency();
		return this.createTicket(this.me, fields);
	}

	async update(n: number, ifVersion: number, patch: TicketPatch): Promise<Ticket> {
		await this.latency();
		return this.applyUpdate(this.me, n, patch, ifVersion);
	}

	async release(n: number): Promise<Ticket> {
		await this.latency();
		const t = this.must(n);
		if (!t.lease) return t;
		return this.dropLease(this.me, t, 'lease.released');
	}

	async comments(n: number): Promise<Comment[]> {
		await sleep(20);
		this.must(n);
		return [...(this.comments_.get(n) ?? [])];
	}

	async addComment(n: number, body: string): Promise<Comment> {
		await this.latency();
		return this.comment(this.me, n, body);
	}

	async extras(n: number): Promise<{ attachments: Attachment[]; links: Link[] }> {
		await sleep(20);
		this.must(n);
		// The simulator has no links.
		return { attachments: (this.attachments_.get(n) ?? []).map(({ url: _, ...a }) => a), links: [] };
	}

	async attach(n: number, file: File): Promise<void> {
		await this.latency();
		this.must(n);
		if (file.size > 100 << 20) throw new ApiError('too_large', 'file larger than 100 MiB', 'attachments are limited to 100 MiB per file');
		const a = {
			id: this.nextAttachment++,
			name: file.name,
			size: file.size,
			content_type: file.type || 'application/octet-stream',
			sha256: '',
			author: this.me,
			created_at: iso(),
			url: URL.createObjectURL(file)
		};
		this.attachments_.set(n, [...(this.attachments_.get(n) ?? []), a]);
		this.emit({ actor: this.me, type: 'attachment.added', attachment: { id: a.id, n }, summary: `attached ${a.name}` });
	}

	async removeAttachment(n: number, id: number): Promise<void> {
		await this.latency();
		this.must(n);
		const list = this.attachments_.get(n) ?? [];
		if (!list.some((a) => a.id === id)) throw new ApiError('not_found', `attachment ${id} not found on ${fmtId(n)}`);
		this.attachments_.set(n, list.filter((a) => a.id !== id));
		this.emit({ actor: this.me, type: 'attachment.removed', removedAttachment: { id, n }, summary: 'removed an attachment' });
	}

	attachmentURL(n: number, id: number): string {
		return this.attachments_.get(n)?.find((a) => a.id === id)?.url ?? '';
	}

	async deleteTicket(n: number, ifVersion: number): Promise<void> {
		await this.latency();
		const t = this.must(n);
		const id = fmtId(n);
		if (t.version !== ifVersion) throw new ApiError('version_conflict', `${id} is at version ${t.version}, not ${ifVersion}`, 're-read it and confirm it should still be deleted');
		if (t.lease && t.lease.holder !== this.me) throw new ApiError('lease_held', `${id} is leased by ${t.lease.holder}`, 'wait until the lease is released or expires');
		const all = [...this.tickets.values()];
		const kids = all.filter((x) => x.parent === n).map((x) => fmtId(x.n));
		if (kids.length) throw new ApiError('in_use', `${id} has children: ${kids.join(', ')}`, 're-parent or delete them first, or cancel it instead');
		const open = all.filter((x) => x.depends_on?.includes(n) && !this.satisfies(x.status_id)).map((x) => fmtId(x.n));
		if (open.length) throw new ApiError('in_use', `open tickets depend on ${id}: ${open.join(', ')}`, 'remove the dependency or finish them first, or cancel it instead');
		for (const x of all) {
			if (!x.depends_on?.includes(n)) continue;
			const deps = x.depends_on.filter((d) => d !== n);
			this.put({ ...x, depends_on: deps.length ? deps : undefined, version: x.version + 1, updated_at: iso() }, 'ticket.updated', this.me, 'changed dependencies');
		}
		this.tickets.delete(n);
		this.comments_.delete(n);
		this.attachments_.delete(n);
		this.hist.delete(n);
		this.emit({ actor: this.me, type: 'ticket.deleted', deleted: n, summary: 'deleted' });
	}

	async deleteComment(n: number, id: number): Promise<void> {
		await this.latency();
		this.must(n);
		const list = this.comments_.get(n) ?? [];
		const c = list.find((c) => c.id === id);
		if (!c) throw new ApiError('not_found', `comment ${id} not found on ${fmtId(n)}`);
		if (this.scope !== 'admin' && c.author !== this.me) {
			throw new ApiError('forbidden', `comment ${id} on ${fmtId(n)} is ${c.author}'s`, "only the comment's author or an admin can delete it");
		}
		this.comments_.set(n, list.filter((c) => c.id !== id));
		this.emit({ actor: this.me, type: 'comment.deleted', deletedComment: { id, n }, summary: 'deleted a comment' });
	}

	async history(n: number): Promise<Change[]> {
		await sleep(20);
		this.must(n);
		return [...(this.hist.get(n) ?? [])].reverse();
	}

	async putStatuses(next: Status[]): Promise<Status[]> {
		await this.latency();
		const names = new Set<string>();
		for (const s of next) {
			const name = s.name.trim().toLowerCase().replace(/\s+/g, '_');
			if (!name) throw new ApiError('invalid', 'Status names cannot be empty.');
			if (names.has(name)) throw new ApiError('invalid', `Two statuses are named “${name}”.`);
			names.add(name);
			s.name = name;
		}
		const keep = new Set(next.filter((s) => s.id).map((s) => s.id));
		for (const t of this.tickets.values()) {
			if (!keep.has(t.status_id)) {
				const st = this.statuses.find((s) => s.id === t.status_id)!;
				throw new ApiError('in_use', `“${st.name}” still has tickets.`, 'Move its tickets to another status first.');
			}
		}
		if (!next.some((s) => s.category === 'todo') || !next.some((s) => s.category === 'done')) {
			throw new ApiError('invalid', 'Keep at least one todo and one done status.');
		}
		let maxId = Math.max(0, ...this.statuses.map((s) => s.id));
		this.statuses = next.map((s) => ({ ...s, id: s.id || ++maxId }));
		this.emit({ actor: this.me, type: 'statuses.set', statuses: this.statuses.map((s) => ({ ...s })) });
		return this.statuses;
	}

	// ── projects (the engine's rules, internal/engine ops.go) ───────────────

	async createProject(prefix: string, name: string): Promise<Project[]> {
		await this.latency();
		const p = prefix.trim().toUpperCase();
		if (!/^[A-Z][A-Z0-9]{0,9}$/.test(p)) throw new ApiError('invalid', `prefix "${p}" must be a letter then letters or digits, at most 10`, 'e.g. AUTH, OPS, WEB2');
		if (!name.trim()) throw new ApiError('invalid', 'project name must be 1-64 characters');
		const taken = this.projects.find((x) => x.prefix === p);
		if (taken) throw new ApiError('invalid', `prefix ${p} is taken by project "${taken.name}"`);
		const id = Math.max(0, ...this.projects.map((x) => x.id)) + 1;
		this.projects = [...this.projects, { id, prefix: p, name: name.trim() }];
		this.emit({ actor: this.me, type: 'project.created', projects: this.projects.map((x) => ({ ...x })) });
		return this.projects;
	}

	async updateProject(id: number, patch: { prefix?: string; name?: string }): Promise<Project[]> {
		await this.latency();
		const cur = this.projects.find((x) => x.id === id);
		if (!cur) throw new ApiError('invalid', 'unknown project');
		const next = { ...cur };
		if (patch.name !== undefined) {
			if (!patch.name.trim()) throw new ApiError('invalid', 'project name must be 1-64 characters');
			next.name = patch.name.trim();
		}
		if (patch.prefix !== undefined && patch.prefix.trim().toUpperCase() !== cur.prefix) {
			const p = patch.prefix.trim().toUpperCase();
			if ((this.nextNum.get(id) ?? 1) > 1) throw new ApiError('invalid', `${cur.prefix} has issued ticket ids, so its prefix is fixed`, "ids are never reused or renamed; the project's name can change");
			if (!/^[A-Z][A-Z0-9]{0,9}$/.test(p)) throw new ApiError('invalid', `prefix "${p}" must be a letter then letters or digits, at most 10`);
			if (this.projects.some((x) => x.prefix === p)) throw new ApiError('invalid', `prefix ${p} is taken`);
			next.prefix = p;
		}
		this.projects = this.projects.map((x) => (x.id === id ? next : x));
		this.emit({ actor: this.me, type: 'project.updated', projects: this.projects.map((x) => ({ ...x })) });
		return this.projects;
	}

	async deleteProject(id: number): Promise<Project[]> {
		await this.latency();
		const cur = this.projects.find((x) => x.id === id);
		if (!cur) return this.projects;
		if ((this.nextNum.get(id) ?? 1) > 1) throw new ApiError('in_use', `${cur.prefix} has issued ticket ids`, 'a project with history stays; cancel its tickets instead');
		if (this.projects.length === 1) throw new ApiError('in_use', `${cur.prefix} is the workspace's only project`, 'change its prefix or name instead');
		this.projects = this.projects.filter((x) => x.id !== id);
		this.emit({ actor: this.me, type: 'project.deleted', projects: this.projects.map((x) => ({ ...x })) });
		return this.projects;
	}

	/** The next id on project p: its prefix and number, interned to the UI's number. */
	private issue(p: number): number {
		const prefix = this.projects.find((x) => x.id === p)!.prefix;
		const num = this.nextNum.get(p) ?? 1;
		this.nextNum.set(p, num + 1);
		return internId(`${prefix}-${num}`);
	}

	// ── simulator controls (mock only) ─────────────────────────────────────

	setSpeed(x: number) {
		// Rescale what agents are already waiting on, so a speed change is felt now.
		const now = Date.now();
		const k = this.speed / x;
		for (const a of this.agents) {
			a.nextAt = now + Math.max(0, a.nextAt - now) * k;
			a.workUntil = now + Math.max(0, a.workUntil - now) * k;
		}
		this.commander.nextAt = now + Math.max(0, this.commander.nextAt - now) * k;
		this.commander.surgeUntil = now + Math.max(0, this.commander.surgeUntil - now) * k;
		this.speed = x;
	}

	setPaused(p: boolean) {
		if (p === this.paused) return;
		this.paused = p;
		if (p) {
			this.pausedAt = Date.now();
			return;
		}
		// Time stood still for the agents: shift every lease and timer forward
		// so nothing expires just because the dispatcher paused the run.
		const gap = Date.now() - this.pausedAt;
		for (const a of this.agents) {
			a.nextAt += gap;
			a.workUntil += gap;
		}
		this.commander.nextAt += gap;
		for (const t of this.tickets.values()) {
			if (!t.lease) continue;
			const lease = {
				...t.lease,
				acquired_at: iso(Date.parse(t.lease.acquired_at) + gap),
				renewed_at: iso(Date.parse(t.lease.renewed_at) + gap),
				expires_at: iso(Date.parse(t.lease.expires_at) + gap)
			};
			this.put({ ...t, lease }, 'lease.renewed', t.lease.holder);
		}
	}

	/** Apply `count` priority shuffles at once to stress the render path. */
	burst(count = 200) {
		const pool = [...this.tickets.values()].filter((t) => t.status_id === 1);
		for (let i = 0; i < count && pool.length; i++) {
			const t = pool[Math.floor(this.rnd() * pool.length)];
			const cur = this.tickets.get(t.n)!;
			this.applyUpdate('triage-bot', t.n, { priority: Math.floor(this.rnd() * 4) as Priority }, cur.version);
		}
	}

	/** Drop the live link for a few seconds; changes queue and replay on reconnect. */
	dropConnection(ms = 3000) {
		this.offline = true;
		for (const l of this.listeners) l.onLink('reconnecting');
		setTimeout(() => {
			this.offline = false;
			for (const l of this.listeners) l.onLink('live');
			this.flush();
		}, ms);
	}

	// ── engine ─────────────────────────────────────────────────────────────

	private latency() {
		return sleep(8 + this.rnd() * 22);
	}

	private must(n: number) {
		const t = this.tickets.get(n);
		if (!t) throw new ApiError('not_found', `${fmtId(n) || 'That ticket'} does not exist.`);
		return t;
	}

	private status(id: number) {
		return this.statuses.find((s) => s.id === id);
	}

	private satisfies(statusId: number) {
		const s = this.status(statusId);
		return !!s && (s.category === 'done' || s.category === 'cancelled' || !!s.satisfies_deps);
	}

	private depsOpen(t: Ticket) {
		return (t.depends_on ?? []).some((d) => {
			const dep = this.tickets.get(d);
			return dep && !this.satisfies(dep.status_id);
		});
	}

	/** Tickets with an unsatisfied child: containers, which the engine won't claim. */
	private containers() {
		const out = new Set<number>();
		for (const t of this.tickets.values()) if (t.parent && !this.satisfies(t.status_id)) out.add(t.parent);
		return out;
	}

	/** The engine's checkParent: no self-parent, no loop through n. */
	private checkParent(n: number, p: number) {
		if (!p) return;
		if (p === n) throw new ApiError('invalid', `${fmtId(n)} cannot be its own parent`);
		if (!this.tickets.has(p)) throw new ApiError('not_found', `${fmtId(p)} does not exist.`);
		for (let cur: number | undefined = p, hops = 0; cur && hops < 10_000; hops++) {
			if (cur === n) throw new ApiError('cycle', `parent chain would loop through ${fmtId(n)}`);
			cur = this.tickets.get(cur)?.parent;
		}
	}

	private labelIds(names: string[], actor: string): number[] {
		const created: Label[] = [];
		const ids = names.map((raw) => {
			const name = raw.trim().toLowerCase();
			let id = this.labelId.get(name);
			if (id === undefined) {
				id = this.labels.length + 1;
				this.labelId.set(name, id);
				const l = { id, name };
				this.labels.push(l);
				created.push(l);
			}
			return id;
		});
		if (created.length) this.emit({ actor, type: 'labels.created', labels: created });
		return [...new Set(ids)].sort((a, b) => a - b);
	}

	private checkDeps(n: number, deps: number[]) {
		for (const d of deps) {
			if (d === n) throw new ApiError('invalid', 'A ticket cannot depend on itself.');
			if (!this.tickets.has(d)) throw new ApiError('not_found', `${fmtId(d)} does not exist.`);
		}
		// Adding n → d makes a cycle if n is reachable from d.
		const seen = new Set<number>();
		const stack = [...deps];
		while (stack.length) {
			const cur = stack.pop()!;
			if (cur === n) throw new ApiError('cycle', `That dependency would make a cycle through ${fmtId(n)}.`);
			if (seen.has(cur)) continue;
			seen.add(cur);
			stack.push(...(this.tickets.get(cur)?.depends_on ?? []));
		}
	}

	private put(t: Ticket, type: Change['type'], actor: string, summary?: string) {
		const prev = this.tickets.get(t.n);
		const text = !prev || type === 'ticket.created' || t.title !== prev.title || t.body !== prev.body;
		this.tickets.set(t.n, t);
		this.emit({ actor, type, ticket: t, summary, text });
		return t;
	}

	private emit(c: Omit<Change, 'seq' | 'ts'>) {
		const ch: Change = { ...c, seq: ++this.seq, ts: iso() };
		const n = ch.ticket?.n ?? ch.comment?.n ?? ch.deletedComment?.n ?? ch.attachment?.n ?? ch.removedAttachment?.n;
		if (n !== undefined) {
			const h = this.hist.get(n) ?? [];
			h.push(ch);
			if (h.length > 60) h.shift();
			this.hist.set(n, h);
		}
		this.outbox.push(ch);
		if (!this.flushTimer) this.flushTimer = setTimeout(() => this.flush(), 4);
	}

	private flush() {
		this.flushTimer = null;
		if (this.offline || this.outbox.length === 0) return;
		const batch = this.outbox;
		this.outbox = [];
		for (const l of this.listeners) l.onChanges(batch);
	}

	private createTicket(actor: string, f: TicketPatch & { title: string }): Ticket {
		const title = f.title.trim();
		if (!title) throw new ApiError('invalid', 'A ticket needs a title.');
		const project = f.project ?? (this.projects.length === 1 ? this.projects[0].id : undefined);
		if (!this.projects.length) throw new ApiError('invalid', 'the workspace has no projects yet; a ticket needs one', 'an admin must create a project first');
		if (project === undefined) throw new ApiError('invalid', 'project is required: this workspace has several', `projects: ${this.projects.map((p) => p.prefix).join(', ')}`);
		if (!this.projects.some((p) => p.id === project)) throw new ApiError('invalid', 'unknown project');
		// A new ticket has no dependents and no children, so these checks can't see it.
		if (f.depends_on?.length) this.checkDeps(0, f.depends_on);
		if (f.parent) this.checkParent(0, f.parent);
		const n = this.issue(project);
		const now = iso();
		const t: Ticket = {
			n,
			project,
			title,
			body: f.body || undefined,
			status_id: f.status_id ?? 1,
			priority: f.priority ?? 2,
			assignee: this.assignee(actor, f.assignee),
			reporter: actor,
			labels: f.labels?.length ? this.labelIds(f.labels, actor) : undefined,
			depends_on: f.depends_on?.length ? [...f.depends_on].sort((a, b) => a - b) : undefined,
			parent: f.parent || undefined,
			version: 1,
			created_at: now,
			updated_at: now
		};
		return this.put(t, 'ticket.created', actor, 'created');
	}

	private applyUpdate(actor: string, n: number, p: TicketPatch, ifVersion?: number): Ticket {
		const cur = this.must(n);
		if (ifVersion !== undefined && ifVersion !== cur.version) {
			throw new ApiError('version_conflict', `${fmtId(n)} changed since you loaded it.`, 'The latest version is now shown.');
		}
		const next: Ticket = { ...cur };
		const bits: string[] = [];
		if (p.title !== undefined && p.title.trim() !== cur.title) {
			if (!p.title.trim()) throw new ApiError('invalid', 'A ticket needs a title.');
			next.title = p.title.trim();
			bits.push('title');
		}
		if (p.body !== undefined && p.body !== (cur.body ?? '')) {
			next.body = p.body || undefined;
			bits.push('description');
		}
		if (p.priority !== undefined && p.priority !== cur.priority) {
			bits.push(`P${cur.priority} → P${p.priority}`);
			next.priority = p.priority;
		}
		const who = p.assignee === undefined ? undefined : (this.assignee(actor, p.assignee, cur.assignee) ?? '');
		if (who !== undefined && who !== (cur.assignee ?? '')) {
			next.assignee = who || undefined;
			bits.push(who ? `assigned ${who}` : 'unassigned');
		}
		if (p.labels !== undefined) {
			const ids = this.labelIds(p.labels, actor);
			next.labels = ids.length ? ids : undefined;
			bits.push('labels');
		}
		if (p.depends_on !== undefined) {
			this.checkDeps(n, p.depends_on);
			const d = [...new Set(p.depends_on)].sort((a, b) => a - b);
			next.depends_on = d.length ? d : undefined;
			bits.push('dependencies');
		}
		if (p.parent !== undefined && p.parent !== (cur.parent ?? 0)) {
			this.checkParent(n, p.parent);
			next.parent = p.parent || undefined;
			bits.push('parent');
		}
		if (p.status_id !== undefined && p.status_id !== cur.status_id) {
			const to = this.status(p.status_id);
			if (!to) throw new ApiError('invalid', 'Unknown status.');
			bits.push(`${this.status(cur.status_id)?.name} → ${to.name}`);
			next.status_id = p.status_id;
			next.lease = undefined; // a status change releases the lease
		}
		if (!bits.length) return cur;
		next.version = cur.version + 1;
		next.updated_at = iso();
		return this.put(next, 'ticket.updated', actor, bits.join(', '));
	}

	/** Add a comment; an outcome makes it the author's stage result (T-224), and a passed one scores (T-203). */
	private comment(actor: string, n: number, body: string, outcome?: 'passed' | 'failed'): Comment {
		this.must(n);
		const text = body.trim();
		if (!text) throw new ApiError('invalid', 'A comment needs some text.');
		const c: Comment = { id: this.nextComment++, author: actor, body: text, ...(outcome ? { outcome } : {}), created_at: iso() };
		const list = this.comments_.get(n) ?? [];
		list.push(c);
		this.comments_.set(n, list);
		this.emit({
			actor,
			type: 'comment.added',
			comment: { ...c, n },
			...(outcome === 'passed' ? { passed: { principal: actor } } : {}),
			summary: outcome ? `outcome: ${outcome}` : 'commented'
		});
		return c;
	}

	private claim(holder: string, statusName: string, ttl: number): Ticket | undefined {
		const st = this.statuses.find((s) => s.name === statusName);
		if (!st) return;
		let best: Ticket | undefined;
		const containers = this.containers();
		for (const t of this.tickets.values()) {
			if (t.status_id !== st.id || t.lease || this.depsOpen(t) || containers.has(t.n)) continue;
			if (!best || t.priority < best.priority || (t.priority === best.priority && t.n < best.n)) best = t;
		}
		if (!best) return;
		this.seeAgent(holder);
		const now = Date.now();
		const lease = { holder, status_id: st.id, acquired_at: iso(now), renewed_at: iso(now), expires_at: iso(now + ttl) };
		return this.put({ ...best, lease }, 'lease.acquired', holder, `claimed by ${holder}`);
	}

	/** agent.added on a holder's first lease, as the server does: a random avatar among the least used. */
	private seeAgent(principal: string) {
		if (this.avatars.has(principal)) return;
		const use = Array<number>(AVATARS).fill(0);
		for (const a of this.avatars.values()) use[a]++;
		const least = Math.min(...use);
		const pool = use.flatMap((c, i) => (c === least ? [i] : []));
		const avatar = pool[Math.floor(this.rnd() * pool.length)];
		this.avatars.set(principal, avatar);
		this.emit({ actor: principal, type: 'agent.added', agent: { principal, avatar }, summary: `avatar for ${principal}` });
	}

	private dropLease(actor: string, t: Ticket, type: 'lease.released' | 'lease.expired') {
		const holder = t.lease?.holder;
		const next = { ...t, lease: undefined };
		return this.put(next, type, actor, type === 'lease.expired' ? `lease expired (${holder})` : `released by ${actor}`);
	}

	/** What the commander holds, in the order it took them. */
	private commanderHeld(): Ticket[] {
		const name = this.commander.name;
		return [...this.tickets.values()].filter((t) => t.lease?.holder === name).sort((a, b) => (a.lease!.acquired_at < b.lease!.acquired_at ? -1 : 1));
	}

	/** Move a held ticket to another status keeping the lease and its length, as advance with hold does. */
	private holdMove(t: Ticket, to: number) {
		const lease = t.lease!;
		const moved = this.applyUpdate(lease.holder, t.n, { status_id: to });
		const now = Date.now();
		const ttl = Date.parse(lease.expires_at) - Date.parse(lease.renewed_at);
		const kept = { ...lease, status_id: to, acquired_at: iso(now), renewed_at: iso(now), expires_at: iso(now + ttl) };
		this.put({ ...moved, lease: kept }, 'lease.acquired', lease.holder, `held into ${this.status(to)?.name}`);
	}

	/**
	 * One commander move, played on demand (Storybook's Agent View motion
	 * story) or by the simulator: claim from todo, hop a held ticket to the
	 * next status with hold, hand one to the next status without hold (its
	 * lease ends), complete one from review, release one, let one lapse, or
	 * file a new ready ticket.
	 */
	demo(move: 'claim' | 'hop' | 'handoff' | 'complete' | 'release' | 'lapse' | 'ready' | 'score') {
		const name = this.commander.name;
		const held = this.commanderHeld();
		// Prefer a ticket still in todo for release and lapse: it falls back onto the belt.
		const inTodo = held.find((t) => t.status_id === 2) ?? held[0];
		switch (move) {
			case 'claim':
				this.claim(name, 'todo', this.ttl());
				break;
			case 'hop': {
				// The furthest along first, so held work moves on toward review.
				const t = held.find((x) => x.status_id === 3) ?? held.find((x) => x.status_id === 2);
				if (t) this.holdMove(t, t.status_id + 1);
				break;
			}
			case 'handoff': {
				const t = held.find((x) => x.status_id === 2 || x.status_id === 3);
				if (t) this.applyUpdate(name, t.n, { status_id: t.status_id + 1 });
				break;
			}
			case 'complete': {
				const t = held.find((x) => x.status_id === 4);
				if (t) this.applyUpdate(name, t.n, { status_id: 5 });
				break;
			}
			case 'release':
				if (inTodo) this.dropLease(name, inTodo, 'lease.released');
				break;
			case 'lapse': {
				if (!inTodo) break;
				// The board sees it about to run out, then the server expires it.
				const lease = { ...inTodo.lease!, expires_at: iso(Date.now() + 700) };
				const t = this.put({ ...inTodo, lease }, 'lease.renewed', name);
				setTimeout(() => {
					if (this.tickets.get(t.n)?.lease?.holder === name) this.dropLease('system', this.tickets.get(t.n)!, 'lease.expired');
				}, 700);
				break;
			}
			case 'ready':
				this.createTicket('triage-bot', { ...this.makeTicket(), priority: 0, status_id: 2, project: 1 });
				break;
			case 'score': {
				// A worker, never the commander, reports a stage passed (T-203):
				// the first three take turns, so their desks score unevenly.
				const a = this.agents[this.demoScores++ % 3];
				const t = held[0] ?? this.tickets.values().next().value;
				if (!t) break;
				this.seeAgent(a.name);
				this.comment(a.name, t.n, 'Stage done: tests pass.', 'passed');
				break;
			}
		}
	}
	private demoScores = 0;

	/** The commander's turn: heartbeat, then claim toward its target or move one ticket on. */
	private stepCommander(now: number, sp: number) {
		const c = this.commander;
		if (now < c.nextAt) return;
		c.nextAt = now + (800 + this.rnd() * 1700) / sp;
		if (now >= c.surgeUntil) {
			const surge = this.rnd() < 0.04;
			c.target = surge ? 15 + Math.floor(this.rnd() * 6) : 4 + Math.floor(this.rnd() * 3);
			c.surgeUntil = surge ? now + 60_000 / sp : 0;
		}
		const held = this.commanderHeld();
		for (const t of held) {
			if (Date.parse(t.lease!.expires_at) - now < (this.ttl() * 2) / 3) {
				const lease = { ...t.lease!, renewed_at: iso(now), expires_at: iso(now + this.ttl()) };
				this.put({ ...t, lease }, 'lease.renewed', c.name, `heartbeat from ${c.name}`);
			}
		}
		if (held.length < c.target && this.rnd() < 0.6) this.demo('claim');
		else if (held.length) this.demo(this.rnd() < (held.length > c.target ? 0.3 : 0.65) ? 'hop' : 'complete');
	}

	// ── simulation loop ────────────────────────────────────────────────────

	private startSim() {
		if (this.timer) return;
		const now = Date.now();
		this.agents.forEach((a, i) => (a.nextAt = now + 300 + i * 450));
		this.triageAt = now + 2000;
		this.timer = setInterval(() => this.step(), 100);
	}

	private stopSim() {
		if (this.timer) clearInterval(this.timer);
		this.timer = null;
	}

	private ttl() {
		return 45_000 / this.speed;
	}

	private step() {
		if (this.paused) return;
		const now = Date.now();
		const sp = this.speed;

		for (const t of this.tickets.values()) {
			if (t.lease && Date.parse(t.lease.expires_at) <= now) this.dropLease('system', t, 'lease.expired');
		}

		for (const a of this.agents) {
			if (a.nextAt > now) continue;
			const t = a.n !== undefined ? this.tickets.get(a.n) : undefined;
			const holding = t?.lease?.holder === a.name;

			if (!holding) {
				// Idle, or the lease lapsed out from under a crashed agent: claim afresh.
				a.n = undefined;
				a.crashed = false;
				const got = this.claim(a.name, a.role === 'impl' ? 'todo' : 'in_review', this.ttl());
				if (!got) {
					a.nextAt = now + (1500 + this.rnd() * 2000) / sp;
					continue;
				}
				a.n = got.n;
				a.workUntil = now + (6_000 + this.rnd() * 34_000) / sp;
				a.crashed = this.rnd() < 0.08;
				a.nextAt = now + this.ttl() / 3;
				continue;
			}

			if (a.crashed) {
				// A crashed agent stops heartbeating; the lease runs out on the board.
				a.nextAt = Date.parse(t!.lease!.expires_at) + 2000 / sp;
				continue;
			}

			if (now < a.workUntil) {
				const lease = { ...t!.lease!, renewed_at: iso(now), expires_at: iso(now + this.ttl()) };
				this.put({ ...t!, lease }, 'lease.renewed', a.name, `heartbeat from ${a.name}`);
				a.nextAt = now + this.ttl() / 3;
				continue;
			}

			// Finished the stage: its outcome comment first, as the stage skills
			// end (T-224); the passed ones score (T-203). The commander posts none.
			if (a.role === 'impl') {
				this.comment(a.name, t!.n, `Opened PR #${1200 + t!.n % 900}. Tests pass locally with -race.`, 'passed');
				this.applyUpdate(a.name, t!.n, { status_id: 4, assignee: t!.assignee ?? a.name });
			} else if (this.rnd() < 0.82) {
				this.comment(a.name, t!.n, 'Reviewed: clean.', 'passed');
				this.applyUpdate(a.name, t!.n, { status_id: 5 });
			} else {
				this.comment(a.name, t!.n, 'Changes requested: the new path needs a regression test before this can merge.', 'failed');
				this.applyUpdate(a.name, t!.n, { status_id: 2 });
			}
			a.n = undefined;
			a.nextAt = now + (500 + this.rnd() * 1500) / sp;
		}

		this.stepCommander(now, sp);

		if (now >= this.triageAt) {
			this.triageAt = now + (3000 + this.rnd() * 3000) / sp;
			let todo = 0;
			let pick: Ticket | undefined;
			const containers = this.containers();
			for (const t of this.tickets.values()) {
				if (t.status_id === 2) todo++;
				if (t.status_id === 1 && !containers.has(t.n) && (!pick || t.priority < pick.priority || (t.priority === pick.priority && t.n < pick.n))) pick = t;
			}
			if (todo < 60 && pick) this.applyUpdate('triage-bot', pick.n, { status_id: 2 });
			if (this.rnd() < 0.35) this.createTicket('triage-bot', { ...this.makeTicket(), project: this.rnd() < 0.85 ? 1 : 2 });
		}
	}

	// ── seed data ──────────────────────────────────────────────────────────

	private pick<T>(xs: T[]): T {
		return xs[Math.floor(this.rnd() * xs.length)];
	}

	private makeTicket(): TicketPatch & { title: string } {
		const area = this.pick(Object.keys(AREAS));
		const kind = this.pick(Object.keys(KINDS));
		const title = cap(this.pick(KINDS[kind]).replace('{O}', this.pick(AREAS[area])));
		const r = this.rnd();
		const priority = r < 0.03 ? 0 : r < 0.18 ? 1 : r < 0.78 ? 2 : 3;
		const labels = [`area:${area}`, `kind:${kind}`];
		if (this.rnd() < 0.1) labels.push('risk:high');
		if (this.rnd() < 0.05) labels.push('needs:design');
		const body = `Seen while ${this.pick(CONTEXTS)}.\n\n${this.pick(ACCEPTS)}`;
		return { title, body, priority, labels, status_id: 1 };
	}

	private seed(count: number) {
		for (const name of ['area:api', 'area:engine', 'area:sync', 'area:cli', 'area:mcp', 'area:auth', 'area:deploy', 'area:web', 'kind:bug', 'kind:feature', 'kind:chore', 'kind:perf', 'kind:docs', 'kind:epic', 'risk:high', 'needs:design']) {
			this.labelId.set(name, this.labels.length + 1);
			this.labels.push({ id: this.labels.length + 1, name });
		}
		const DAY = 86_400_000;
		const start = Date.now() - 90 * DAY;
		// About 1 in 40 tickets is an epic. Epics are never dependency targets,
		// so a child can't end up depending on its own epic.
		const epics = new Set<number>();
		for (let n = 21; n <= count - 4; n++) if (this.rnd() < 1 / 40) epics.add(n);
		for (let i = 1; i <= count; i++) {
			// Operations work comes in runs (an epic's children mostly share its
			// project); the edges between runs cross projects.
			const n = this.issue(Math.floor(i / 50) % 7 === 3 ? 2 : 1);
			// The registry is fresh when the mock seeds, so numbers follow creation order.
			if (n !== i) throw new Error(`mock seed: ticket ${i} interned as ${n}`);
			const f = this.makeTicket();
			const r = n / count;
			const x = this.rnd();
			let status = 1;
			if (r < 0.2) status = x < 0.85 ? 5 : x < 0.9 ? 6 : 1;
			else if (r < 0.85) status = x < 0.2 ? 5 : x < 0.22 ? 6 : x < 0.25 ? 2 : 1;
			else status = x < 0.25 ? 2 : 1;

			const created = start + r * 88 * DAY + this.rnd() * DAY;
			const updated = status >= 5 ? created + this.rnd() * 3 * DAY : created;
			const t: Ticket = {
				n,
				project: Math.floor(i / 50) % 7 === 3 ? 2 : 1,
				title: f.title,
				body: f.body,
				status_id: status,
				priority: f.priority!,
				reporter: n % 5 === 0 ? 'ci-bot' : HUMANS[n % HUMANS.length],
				labels: f.labels!.map((l) => this.labelId.get(l)!).sort((a, b) => a - b),
				version: 1 + Math.floor(this.rnd() * 4),
				created_at: iso(created),
				updated_at: iso(updated)
			};
			if (status < 5 && n > 20 && this.rnd() < 0.18) {
				const deps = new Set<number>();
				const k = 1 + Math.floor(this.rnd() * 3);
				for (let i = 0; i < k; i++) {
					const d = Math.max(1, n - 1 - Math.floor(this.rnd() * 200));
					if (!epics.has(d)) deps.add(d);
				}
				if (deps.size && !epics.has(n)) t.depends_on = [...deps].sort((a, b) => a - b);
			}
			if (status === 5) t.assignee = this.rnd() < 0.7 ? this.pick(this.agents).name : this.pick(HUMANS);
			else if (this.rnd() < 0.25) t.assignee = this.pick(HUMANS);
			this.tickets.set(n, t);
			this.seq += t.version;
		}
		this.seedEpics(epics, count);

		// A handful of tickets people are holding by hand, and some awaiting review.
		const containers = this.containers();
		const todo = [...this.tickets.values()].filter((t) => t.status_id === 2 && !this.depsOpen(t) && !containers.has(t.n));
		for (let i = 0; i < 12 && todo.length; i++) {
			const t = todo.splice(Math.floor(this.rnd() * todo.length), 1)[0];
			this.tickets.set(t.n, { ...t, status_id: i < 7 ? 3 : 4, assignee: this.pick(HUMANS) });
		}
	}

	/**
	 * Each epic takes the next 4–12 tickets as children. About a fifth nest
	 * under the previous epic (three levels at most), and some children wait
	 * on an earlier sibling. An epic is todo while any child is open.
	 */
	private seedEpics(epics: Set<number>, count: number) {
		const epicLabel = this.labelId.get('kind:epic')!;
		const depth = new Map<number, number>();
		let prev: number | undefined;
		for (const e of [...epics].sort((a, b) => a - b)) {
			const t = this.tickets.get(e)!;
			const area = this.pick(Object.keys(AREAS));
			const kinds = new Set([...Object.keys(KINDS).map((k) => this.labelId.get(`kind:${k}`))]);
			const labels = (t.labels ?? []).filter((l) => !kinds.has(l));
			const epic: Ticket = { ...t, title: cap(this.pick(EPICS).replace('{A}', area)), labels: [...labels, epicLabel].sort((a, b) => a - b), depends_on: undefined };
			let d = 1;
			if (prev !== undefined && e - prev < 60 && (depth.get(prev) ?? 1) < 3 && this.rnd() < 0.2) {
				epic.parent = prev;
				d = depth.get(prev)! + 1;
			}
			depth.set(e, d);
			this.tickets.set(e, epic);
			const kids: Ticket[] = [];
			for (let n = e + 1, want = 4 + Math.floor(this.rnd() * 9); n <= count && kids.length < want; n++) {
				const c = this.tickets.get(n)!;
				if (epics.has(n) || c.parent) continue;
				const sib = kids[kids.length - 1];
				const child: Ticket = { ...c, parent: e };
				if (sib && !this.satisfies(c.status_id) && this.rnd() < 0.35) {
					child.depends_on = [...new Set([...(c.depends_on ?? []), sib.n])].sort((a, b) => a - b);
				}
				this.tickets.set(n, child);
				kids.push(child);
			}
			prev = e;
		}
		// Statuses last, deepest epics first, so a parent sees its sub-epics' final state.
		const kidsOf = new Map<number, number[]>();
		for (const c of this.tickets.values()) if (c.parent) kidsOf.set(c.parent, [...(kidsOf.get(c.parent) ?? []), c.n]);
		for (const e of [...epics].sort((a, b) => (depth.get(b) ?? 0) - (depth.get(a) ?? 0) || b - a)) {
			const t = this.tickets.get(e)!;
			const open = (kidsOf.get(e) ?? []).some((c) => !this.satisfies(this.tickets.get(c)!.status_id));
			this.tickets.set(e, { ...t, status_id: open ? 2 : 5, assignee: open ? t.assignee : (t.assignee ?? this.pick(HUMANS)) });
		}
	}
}
