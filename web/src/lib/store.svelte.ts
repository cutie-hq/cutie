import { tick, untrack } from 'svelte';
import { SvelteMap, SvelteSet } from 'svelte/reactivity';
import { toast } from 'svelte-sonner';
import IdText from '$lib/components/IdText.svelte';
import type { Backend } from '$lib/backend/transport';
import { MockBackend } from '$lib/backend/mock';
import { kindPattern, labelColorIndexes, type BlockPattern } from '$lib/labelColors';
import { toQuery, type Shared } from '$lib/share';
import {
	ApiError,
	CATEGORY_ORDER,
	fmtId,
	idMatcher,
	parseId,
	type Change,
	type Label,
	type LinkState,
	type Person,
	type Project,
	type Scope,
	type Snapshot,
	type Status,
	type Ticket,
	type TicketPatch
} from '$lib/types';

/** Board card row: 108px card + 8px gap. Fixed so columns can virtualise. */
export const CARD_ROW = 116;
export const COLUMN_PAD = 8;
export const LIST_ROW = 36;

/** An agent identity's key (T-190): the lease holder and its agent, "" when the holder is the agent. */
const agentKey = (holder: string, agent?: string) => holder + '\n' + (agent ?? '');

export type ListRow = { kind: 'group'; status: Status; count: number } | { kind: 'ticket'; n: number };
export type ListSort = 'priority' | 'updated' | 'id';

/** An epic's derived progress: its descendant leaves counted by category. */
export interface Progress {
	done: number;
	active: number;
	todo: number;
	cancelled: number;
	total: number;
}

/**
 * The parent tree and the dependency index, rebuilt once per applied batch.
 * "Epic" is a convention, not a concept: a ticket with children. A container
 * is an epic with an unsatisfied child, which the engine refuses to claim.
 */
interface Tree {
	kids: Map<number, number[]>;
	containers: Set<number>;
	progress: Map<number, Progress>;
	dependents: Map<number, number[]>;
}

function push<K, V>(m: Map<K, V[]>, k: K, v: V) {
	const xs = m.get(k);
	if (xs) xs.push(v);
	else m.set(k, [v]);
}

const reducedMotion = () =>
	typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches;

/** Mounted card elements by ticket, so finding one never scans the document. */
export const cards = new Map<number, HTMLElement>();

export function registerCard(node: HTMLElement, n: number) {
	let id = n;
	cards.set(id, node);
	return {
		update(next: number) {
			if (cards.get(id) === node) cards.delete(id);
			id = next;
			cards.set(id, node);
		},
		destroy() {
			if (cards.get(id) === node) cards.delete(id);
		}
	};
}

/** More moves than this in one frame is a bulk change: wash, don't fly. */
const MAX_FLIGHTS = 12;

/**
 * Flies cards from where they were to where they are now. Fixed-position
 * clones do the flying so they are not clipped by the column scrollers, while
 * the real cards stay hidden until they land. All rects are read before any
 * DOM is written, so layout is computed once per batch.
 */
export function fly(moves: Map<number, DOMRect>) {
	if (reducedMotion() || moves.size === 0 || moves.size > MAX_FLIGHTS) return;
	const plan: { el: HTMLElement; from: DOMRect; to: DOMRect }[] = [];
	for (const [n, from] of moves) {
		const el = cards.get(n);
		if (!el) continue;
		const to = el.getBoundingClientRect();
		if (Math.abs(from.left - to.left) < 1 && Math.abs(from.top - to.top) < 1) continue;
		plan.push({ el, from, to });
	}
	for (const { el, from, to } of plan) {
		const clone = el.cloneNode(true) as HTMLElement;
		Object.assign(clone.style, {
			position: 'fixed',
			left: `${to.left}px`,
			top: `${to.top}px`,
			width: `${to.width}px`,
			height: `${to.height}px`,
			margin: '0',
			// Above the board (its sticky headers are z-20) but under the ticket
			// panel (z-40), the full view (z-50) and the palette (z-60).
			zIndex: '30',
			pointerEvents: 'none',
			boxShadow: '0 8px 24px rgb(15 23 42 / 0.16)'
		});
		document.body.appendChild(clone);
		el.style.visibility = 'hidden';
		const a = clone.animate(
			[{ transform: `translate(${from.left - to.left}px, ${from.top - to.top}px)` }, { transform: 'none' }],
			{ duration: 420, easing: 'cubic-bezier(.2,.75,.25,1)' }
		);
		const done = () => {
			clone.remove();
			el.style.visibility = '';
		};
		a.onfinish = done;
		a.oncancel = done;
	}
}

/**
 * One signal per key. Unlike SvelteMap/SvelteSet, reading a key that is not
 * there does not subscribe to the whole collection — so a card asking "am I
 * pending?" only re-runs when *its* answer changes, not on every agent event.
 *
 * Reads never create a key's signal: Svelte does not track state created
 * inside the reaction that reads it, so a lazily created cell would leave its
 * first reader unsubscribed for good (an open ticket's history never
 * refreshed). A read of a missing key subscribes to the key's bucket instead,
 * created up front; the write that creates the cell ticks the bucket, and the
 * reader re-runs and subscribes to the cell itself.
 */
class Cell<V> {
	v = $state<V | undefined>(undefined);
}
const BUCKETS = 1024;
export class Keyed<V> {
	#cells = new Map<number, Cell<V>>();
	#created = Array.from({ length: BUCKETS }, () => new Cell<number>());
	get(k: number) {
		const c = this.#cells.get(k);
		if (c) return c.v;
		void this.#created[k % BUCKETS].v;
		return undefined;
	}
	has(k: number) {
		return this.get(k) !== undefined;
	}
	set(k: number, v: V) {
		const c = this.#cells.get(k);
		if (c) {
			c.v = v;
			return;
		}
		const fresh = new Cell<V>();
		fresh.v = v;
		this.#cells.set(k, fresh);
		const b = this.#created[k % BUCKETS];
		b.v = (untrack(() => b.v) ?? 0) + 1;
	}
	add(k: number) {
		this.set(k, true as V);
	}
	delete(k: number) {
		const c = this.#cells.get(k);
		if (c) c.v = undefined;
	}
}


const LAST_VIEW = 'cutie.lastView';
/** The project the views show (its id), remembered in this browser; absent = all. */
const CURRENT_PROJECT = 'cutie.project';
function storedProject(): number | null {
	try {
		const v = Number(localStorage.getItem(CURRENT_PROJECT));
		return v > 0 ? v : null;
	} catch {
		return null;
	}
}
/** The board's filters (not the search text) and the list's sort, remembered per workspace in this browser. */
const FILTERS = 'cutie.filters:';
type StoredFilters = {
	priority?: number;
	assignee?: string;
	reportedByMe?: true;
	/** Reported by someone else (kept from a shared link, T-233). */
	reporter?: string;
	labels?: string[];
	epic?: number;
	hideEpics?: true;
	sort?: ListSort;
};

type View = 'board' | 'list' | 'graph' | 'agents';
function storedView(): View {
	try {
		const v = localStorage.getItem(LAST_VIEW);
		return v === 'list' || v === 'graph' || v === 'agents' ? v : 'board';
	} catch {
		return 'board';
	}
}

class BoardStore {
	backend!: Backend;
	mock = $state.raw<MockBackend | null>(null);

	ready = $state(false);
	/** Why the board could not load (shown instead of the board). */
	loadError = $state<string | null>(null);
	workspace = $state('');
	me = $state('');
	scope = $state<Scope>('read');
	/** Whether this sign-in may mint and rotate tokens (an SSO sign-in, or a server allowing insecure minting; T-169). */
	canMint = $state(false);
	/** A local board served by qt ui (T-199): there is no sign-in, and no tokens, sessions, invites, CI or audit to manage. */
	local = $state(false);
	/** The server's build (the version shown), and this UI bundle's. */
	serverVersion = $state('dev');
	readonly uiVersion = __CUTIE_VERSION__;
	/** In id order. A new workspace has none until an admin creates one. */
	projects = $state.raw<Project[]>([]);
	/** Current members' principals, sorted (member.* keeps it live): who can be assigned. */
	members = $state.raw<string[]>([]);
	/** GET /v1/people?all=true: members and former members, with display names where known. */
	people = $state.raw<Person[]>([]);
	/** Each agent identity's avatar index, by agentKey (agent.added keeps it live). */
	private avatars = $state.raw(new Map<string, number>());
	/**
	 * Every live passed outcome comment (T-203), by ticket (the UI's number): comment id → the
	 * agentKey of the identity that posted it. A desk's score counts those on
	 * the tickets in view (floor/model.ts). Plain maps, mutated in place;
	 * `passedRev` says they changed. Not in the snapshot: loaded from
	 * /v1/agents/passed when the Agent View opens (`wantPassed`), then kept
	 * live by the stream.
	 */
	readonly passed = new Map<number, Map<number, string>>();
	passedRev = $state(0);
	/** `passed` is loaded and live: until then the desks show no score. */
	passedLoaded = $state(false);
	/** The event `passed` is current at: the stream's changes up to it are already in it. */
	private passedSeq = 0;
	/** While the fetch is in flight, the changes that touch `passed`, to apply past its seq. */
	private passedHeld: Change[] | null = null;
	/** Bumped on each fetch and reset, so a stale answer is dropped. */
	private passedGen = 0;
	/** How many Agent Views want `passed` (mounted): a reset fetches again only for them. */
	private passedWanted = 0;
	private names = $derived(new Map(this.people.filter((p) => p.name).map((p) => [p.principal, p.name!])));
	/** The project the board, list and graph show (null = every project). */
	currentProject = $state<number | null>(storedProject());
	statuses = $state.raw<Status[]>([]);
	/** The workspace's ready status (id, so a rename keeps it), loaded with the snapshot. */
	readyStatusId = $state(0);
	labels = $state.raw<Label[]>([]);
	tickets = new SvelteMap<number, Ticket>();
	/** Bumped once per applied batch; derived views key off it, not off 5,000 signals. */
	rev = $state(0);
	seq = $state(0);
	link = $state<LinkState>('connecting');
	/** A shown-once secret (a new token) is on screen: a sign-out waits until it is dismissed. */
	holdSignOut = $state(false);
	now = $state(Date.now());

	// filters
	#q = $state('');
	/** The search box. Setting it schedules a server full-text search (title, body and comments). */
	get q() {
		return this.#q;
	}
	set q(v: string) {
		this.#q = v;
		this.search(false);
	}
	/** The server's matches for the query `q` (trimmed, lowercased); unioned with the instant local match. */
	searchHits = $state.raw<{ q: string; ids: Set<number> } | null>(null);
	/** The last query the server refused as too broad (over 10,000 matches): the search box asks for more. Kept while typing until the next answer, so the note doesn't flicker. */
	searchTooBroad = $state<string | null>(null);
	labelFilter = $state.raw<number[]>([]);
	assigneeFilter = $state<string | null>(null);
	/** Only tickets this principal created (the "Reported by me" filter sets it to me). */
	reporterFilter = $state<string | null>(null);
	priorityFilter = $state<number | null>(null);
	/** Only this epic and its descendants. */
	epicFilter = $state<number | null>(null);
	/** Leave tickets that have children out of the columns. */
	hideEpics = $state(false);
	/**
	 * Shared-filters mode (T-233): the filters came from a shared link's query
	 * string. While it is on they live in the URL, never in this browser's saved
	 * filters or project; only the banner's Keep these or ✕ ends it.
	 */
	shared = $state(false);

	// UI
	selected = $state<number | null>(null);
	open = $state<number | null>(null);
	/** How the open ticket shows: the side panel, or the full view over the board. */
	view = $state<'panel' | 'full'>('panel');
	/** Board, list or graph, whichever was shown last: drawn behind a fresh /tickets/AUTH-n. */
	lastView = $state<View>(storedView());
	creating = $state(false);
	palette = $state(false);
	listSort = $state<ListSort>('priority');
	collapsed = new SvelteSet<number>();
	listCollapsed = new SvelteSet<number>();
	pending = new Keyed<true>();
	/** n → seq of the agent change that last touched it (drives the wash). */
	touched = new Keyed<number>();
	/** n → bump counter so the open ticket can refresh comments/history. */
	activity = new Keyed<number>();
	sim = $state({ speed: 1, paused: false });

	/**
	 * n → this browser's unsaved edits to the ticket, oldest first, over the
	 * server's latest copy; the board shows the edits applied to it. Writes
	 * chain: each sends the version the one before it produced (T-194).
	 */
	private inflight = new Map<number, { server: Ticket; patches: TicketPatch[]; version: Promise<number> }>();
	private queue: Change[] = [];
	private raf = 0;
	private searchTimer: ReturnType<typeof setTimeout> | undefined;
	private searchAbort: AbortController | null = null;
	/** Text changed while a search was in flight: run it again when it lands. */
	private searchDirty = false;
	/** The current query's search has failed and said so; refreshes retry quietly. */
	private searchFailed = false;

	canWrite = $derived(this.scope !== 'read');
	/** A ticket needs a project: none yet means nothing can be created. */
	canCreate = $derived(this.scope !== 'read' && this.projects.length > 0);
	projectById = $derived(new Map(this.projects.map((p) => [p.id, p])));
	/** Every project's prefix: what makes a query look like a ticket id. */
	prefixes = $derived(this.projects.map((p) => p.prefix));
	isAdmin = $derived(this.scope === 'admin');
	/** Comment delete: your own with write scope, anyone's as admin (the server decides; this hides the button). */
	canDeleteComment(author: string) {
		return this.isAdmin || (this.canWrite && author === this.me);
	}
	/** A stale tab: the UI bundle and the server are different known builds. */
	versionMismatch = $derived(
		this.serverVersion !== 'dev' && this.uiVersion !== 'dev' && this.serverVersion !== this.uiVersion
	);
	statusById = $derived(new Map(this.statuses.map((s) => [s.id, s])));
	labelById = $derived(new Map(this.labels.map((l) => [l.id, l])));
	labelByName = $derived(new Map(this.labels.map((l) => [l.name, l])));
	/** Each `key:value` label's colour index, by creation order within its key ($lib/labelColors). */
	labelColorIndex = $derived(labelColorIndexes(this.labels));
	/** A label value's static colour (`var(--label-N)`); undefined for a label without a key. */
	labelColor(name: string): string | undefined {
		const i = this.labelColorIndex.get(name);
		return i === undefined ? undefined : `var(--label-${i})`;
	}
	/**
	 * A ticket's `LabelBlock`: the fill is its `area:` value's colour and the
	 * pattern its `kind:` (`kindPattern`). A ticket with several of either uses
	 * the first by name; with no area the fill is undefined (the neutral).
	 */
	ticketBlock(t: Ticket): { fill?: string; pattern: BlockPattern } {
		let area: string | undefined;
		let kind: string | undefined;
		for (const id of t.labels ?? []) {
			const name = this.labelById.get(id)?.name;
			if (!name) continue;
			if (name.startsWith('area:') && (area === undefined || name < area)) area = name;
			if (name.startsWith('kind:') && (kind === undefined || name < kind)) kind = name;
		}
		return { fill: area && this.labelColor(area), pattern: kindPattern(kind?.slice('kind:'.length)) };
	}
	ordered = $derived(
		[...this.statuses].sort(
			(a, b) => CATEGORY_ORDER.indexOf(a.category) - CATEGORY_ORDER.indexOf(b.category) || a.position - b.position
		)
	);
	filtering = $derived(
		this.q.trim() !== '' ||
			this.labelFilter.length > 0 ||
			this.assigneeFilter !== null ||
			this.reporterFilter !== null ||
			this.priorityFilter !== null ||
			this.epicFilter !== null ||
			this.hideEpics
	);

	tree = $derived.by(() => {
		void this.rev;
		return untrack(() => this.buildTree());
	});
	/** Last batch's progress objects, reused when unchanged so epic cards don't re-render. */
	private lastProgress = new Map<number, Progress>();

	/** Every ticket's id, bucketed by status and sorted the way agents claim them. */
	columns = $derived.by(() => {
		void this.rev;
		const q = this.q.trim().toLowerCase();
		const idQ = idMatcher(q, this.prefixes);
		const project = this.currentProject;
		// Server hits apply only to the query they answered.
		const hits = this.searchHits?.q === q ? this.searchHits.ids : null;
		const labels = this.labelFilter;
		const who = this.assigneeFilter;
		const reporter = this.reporterFilter;
		const prio = this.priorityFilter;
		const epic = this.epicFilter;
		const kids = epic !== null || this.hideEpics ? this.tree.kids : null;
		const hideEpics = this.hideEpics;
		const buckets = new Map<number, Ticket[]>();
		for (const s of this.statuses) buckets.set(s.id, []);
		const all = untrack(() => [...this.tickets.values()]);
		for (const t of all) {
			if (project !== null && t.project !== project) continue;
			if (idQ ? !idQ(t.n) : q && !t.title.toLowerCase().includes(q) && !hits?.has(t.n)) continue;
			if (labels.length && !labels.every((l) => t.labels?.includes(l))) continue;
			if (who !== null && (who === '' ? !!t.assignee : t.assignee !== who && t.lease?.holder !== who)) continue;
			if (reporter !== null && t.reporter !== reporter) continue;
			if (prio !== null && t.priority !== prio) continue;
			if (hideEpics && kids!.has(t.n)) continue;
			if (epic !== null && t.n !== epic && !this.ancestors(t.n).includes(epic)) continue;
			buckets.get(t.status_id)?.push(t);
		}
		const out = new Map<number, number[]>();
		for (const [sid, list] of buckets) {
			const cat = this.statusById.get(sid)?.category;
			if (cat === 'done' || cat === 'cancelled') list.sort((a, b) => (a.updated_at < b.updated_at ? 1 : -1));
			else list.sort((a, b) => a.priority - b.priority || a.n - b.n);
			out.set(sid, list.map((t) => t.n));
		}
		return out;
	});

	/** Per status: the project in view's tickets (all of them with every project shown), leased and claimable. */
	totals = $derived.by(() => {
		void this.rev;
		const project = this.currentProject;
		const out = new Map<number, { all: number; leased: number; ready: number }>();
		for (const s of this.statuses) out.set(s.id, { all: 0, leased: 0, ready: 0 });
		for (const t of untrack(() => [...this.tickets.values()])) {
			if (project !== null && t.project !== project) continue;
			const c = out.get(t.status_id);
			if (!c) continue;
			c.all++;
			if (t.lease) c.leased++;
			else if (this.claimable(t, true)) c.ready++;
		}
		return out;
	});

	listRows = $derived.by(() => {
		const rows: ListRow[] = [];
		const sort = this.listSort;
		for (const s of this.ordered) {
			let ids = this.columns.get(s.id) ?? [];
			rows.push({ kind: 'group', status: s, count: ids.length });
			if (this.listCollapsed.has(s.id)) continue;
			if (sort === 'id') ids = [...ids].sort((a, b) => b - a);
			else if (sort === 'updated') {
				const at = (n: number) => untrack(() => this.tickets.get(n)?.updated_at ?? '');
				ids = [...ids].sort((a, b) => (at(a) < at(b) ? 1 : -1));
			}
			for (const n of ids) rows.push({ kind: 'ticket', n });
		}
		return rows;
	});

	/** The assignee filter's choices: current members, plus anyone an open (todo or active) ticket still names or a lease holds. Former members drop out once nothing open names them. */
	assignees = $derived.by(() => {
		void this.rev;
		const s = new Set<string>(this.members);
		const statuses = this.statusById;
		for (const t of untrack(() => [...this.tickets.values()])) {
			if (t.lease) s.add(t.lease.holder);
			if (!t.assignee || s.has(t.assignee)) continue;
			const cat = statuses.get(t.status_id)?.category;
			if (cat === 'todo' || cat === 'active') s.add(t.assignee);
		}
		return [...s].sort();
	});

	/** The avatar (an index into the sprite set) the server gave the agent identity (a lease's holder and agent); undefined until its first lease. */
	avatarOf(holder: string, agent?: string): number | undefined {
		return this.avatars.get(agentKey(holder, agent));
	}

	/** Every agent identity the server has given an avatar (it has leased at least once). */
	get knownAgents(): { holder: string; agent?: string }[] {
		return [...this.avatars.keys()].map((k) => {
			const [holder, agent] = k.split('\n');
			return agent ? { holder, agent } : { holder };
		});
	}

	/** A principal as people read it: their display name when known, else the principal (e.g. root). */
	nameOf(principal: string): string {
		return this.names.get(principal) ?? principal;
	}

	/** Refresh the people directory: at load and whenever membership changes. A failure keeps the old list (names fall back to principals). */
	async loadPeople() {
		try {
			this.people = await this.backend.people(true);
		} catch (e) {
			console.warn('people', e);
		}
	}

	// ── lifecycle ──────────────────────────────────────────────────────────

	async init(backend: Backend) {
		this.backend = backend;
		this.mock = backend instanceof MockBackend ? backend : null;
		let snap: Snapshot;
		try {
			snap = await backend.load();
		} catch (e) {
			if (e instanceof ApiError && e.code === 'unauthorized') this.link = 'signed-out';
			else this.loadError = e instanceof Error ? e.message : String(e);
			return;
		}
		this.applySnapshot(snap);
		this.restoreFilters();
		this.collapsed.clear();
		for (const s of snap.statuses) {
			if (s.category === 'done' || s.category === 'cancelled') {
				this.collapsed.add(s.id);
				this.listCollapsed.add(s.id);
			}
		}
		this.ready = true;
		$effect.root(() => {
			$effect(() => this.saveFilters());
		});
		this.loadPeople();
		backend.subscribe(snap.seq, {
			onChanges: (cs) => this.enqueue(cs),
			onLink: (l) => (this.link = l),
			onReset: (s) => {
				this.applySnapshot(s);
				toast('The board was reloaded', { description: 'The server’s history changed (restored from a backup?).' });
			}
		});
		setInterval(() => (this.now = Date.now()), 1000);
	}

	/**
	 * The Agent View opened: load the passed outcomes, unless they are loaded
	 * or on their way (T-203). Returns its release, for when it closes; what
	 * is loaded stays live.
	 */
	wantPassed(): () => void {
		this.passedWanted++;
		if (!this.passedLoaded && !this.passedHeld) void this.loadPassed();
		return () => this.passedWanted--;
	}

	/**
	 * Fetch the passed outcomes and the seq they are current at. The stream's
	 * changes that touch them while the fetch is in flight are held, then
	 * those past that seq applied; from then on apply() keeps them live.
	 */
	private async loadPassed() {
		const gen = ++this.passedGen;
		this.passedHeld = [];
		try {
			const r = await this.backend.passed();
			if (gen !== this.passedGen) return;
			this.passed.clear();
			for (const a of r.agents ?? []) {
				const key = agentKey(a.principal, a.agent);
				for (const [n, id] of a.passed) this.addPassed(n, id, key);
			}
			this.passedSeq = r.seq;
			const held = this.passedHeld;
			this.passedHeld = null;
			for (const c of held) if (c.seq > r.seq) this.applyPassed(c);
			this.passedLoaded = true;
			this.passedRev++;
		} catch (e) {
			if (gen !== this.passedGen) return;
			this.passedHeld = null;
			console.warn('loading the agents’ passed outcomes failed; retrying', e);
			setTimeout(() => {
				if (gen === this.passedGen && this.passedWanted && !this.passedLoaded && !this.passedHeld) void this.loadPassed();
			}, 5000);
		}
	}

	/** One change's effect on `passed` (T-203): a passed outcome adds its pair, a deleted comment or ticket drops its own. */
	private applyPassed(c: Change) {
		let changed = false;
		if (c.passed && c.comment) {
			this.addPassed(c.comment.n, c.comment.id, agentKey(c.passed.principal, c.passed.agent));
			changed = true;
		}
		if (c.deletedComment && this.passed.get(c.deletedComment.n)?.delete(c.deletedComment.id)) changed = true;
		if (c.deleted !== undefined && this.passed.delete(c.deleted)) changed = true;
		if (changed) this.passedRev++;
	}

	/** Record a passed outcome comment (T-203): comment `id` on ticket `n`, by the identity `key`. */
	private addPassed(n: number, id: number, key: string) {
		const m = this.passed.get(n);
		if (m) m.set(id, key);
		else this.passed.set(n, new Map([[id, key]]));
	}

	/** Replace all board state with a snapshot (first load, or a history reset). */
	private applySnapshot(snap: Snapshot) {
		this.queue = [];
		this.workspace = snap.workspace;
		this.me = snap.me;
		this.scope = snap.scope;
		this.canMint = snap.canMint;
		this.local = snap.local;
		this.serverVersion = snap.version || 'dev';
		this.setProjects(snap.projects);
		this.members = snap.members;
		this.avatars = new Map(snap.agents.map((a) => [agentKey(a.principal, a.agent), a.avatar]));
		// A new history (first load, or a cursor reset): the passed outcomes
		// load again, now if an Agent View is open, else when one opens.
		this.passedGen++;
		this.passedHeld = null;
		this.passedLoaded = false;
		this.passed.clear();
		this.passedRev++;
		if (this.passedWanted) void this.loadPassed();
		this.statuses = snap.statuses;
		this.labels = snap.labels;
		this.readyStatusId = snap.readyStatusId;
		this.tickets.clear();
		for (const t of snap.tickets) this.tickets.set(t.n, t);
		// Writes still saving belong to the old history: they no longer touch the board.
		for (const n of this.inflight.keys()) this.pending.delete(n);
		this.inflight.clear();
		this.seq = snap.seq;
		// The full view shows "not found" for a missing ticket; the panel closes.
		if (this.open !== null && !this.tickets.has(this.open) && this.view === 'panel') this.open = null;
		this.rev++;
	}

	async signOut() {
		try {
			await this.backend.signOut();
		} finally {
			location.assign('/signin');
		}
	}

	/** Fetch a ticket's body (not part of the snapshot) into the store. */
	async loadBody(n: number) {
		const t = this.tickets.get(n);
		if (!t || t.body !== undefined) return;
		try {
			const body = await this.backend.body(n);
			const cur = this.tickets.get(n);
			if (cur && cur.version === t.version && cur.body === undefined) this.tickets.set(n, { ...cur, body: body || '' });
		} catch (e) {
			this.fail(e, n);
		}
	}

	// ── live changes, applied once per frame ───────────────────────────────

	private enqueue(cs: Change[]) {
		this.queue.push(...cs);
		if (!this.raf) this.raf = requestAnimationFrame(() => this.drain());
	}

	private async drain() {
		this.raf = 0;
		const cs = this.queue;
		this.queue = [];
		if (!cs.length) return;

		// Measure cards an agent is about to move, before the DOM changes.
		const movers: number[] = [];
		for (const c of cs) {
			const t = c.ticket;
			if (!t || c.actor === this.me || !cards.has(t.n)) continue;
			const prev = this.tickets.get(t.n);
			if (prev && (prev.status_id !== t.status_id || prev.priority !== t.priority)) movers.push(t.n);
		}
		const from = new Map<number, DOMRect>();
		if (movers.length <= 12) for (const n of movers) from.set(n, cards.get(n)!.getBoundingClientRect());

		let text = false;
		for (const c of cs) text = this.apply(c) || text;
		this.seq = cs[cs.length - 1].seq;
		this.rev++;
		// A new ticket, an edited title/body or a comment may change what the search matches.
		if (text) this.search(true);

		if (from.size) {
			await tick();
			fly(from);
		}
	}

	/** Apply one change; true when it added a ticket, changed a title or body, or added or deleted a comment. */
	private apply(c: Change): boolean {
		let text = false;
		if (c.ticket) {
			const t = c.ticket;
			const cur = this.tickets.get(t.n);
			// The backend flags text changes: bodies the board never loaded can't be compared here.
			text = !cur || !!c.text;
			const q = this.inflight.get(t.n);
			if (q) {
				// Edits still saving stay on top of the new server copy. Lease
				// traffic does not bump the version, so >= takes it too.
				if (t.version >= q.server.version) {
					q.server = t;
					this.tickets.set(t.n, this.withEdits(q));
				}
			} else if (!cur || t.version >= cur.version) this.tickets.set(t.n, t);
			if (c.actor !== this.me) this.touched.set(t.n, c.seq);
			this.bump(t.n);
		}
		if (c.comment) this.bump(c.comment.n);
		if (c.deletedComment) this.bump(c.deletedComment.n);
		if (c.attachment) this.bump(c.attachment.n);
		if (c.removedAttachment) this.bump(c.removedAttachment.n);
		// Comments are searched too.
		if (c.comment || c.deletedComment) text = true;
		if (c.deleted !== undefined) this.forget(c.deleted, c.actor !== this.me);
		if (c.statuses) this.statuses = c.statuses;
		if (c.projects) this.setProjects(c.projects);
		if (c.members) {
			this.members = c.members;
			this.loadPeople();
		}
		if (c.agent) this.avatars = new Map(this.avatars).set(agentKey(c.agent.principal, c.agent.agent), c.agent.avatar);
		// The passed outcomes (T-203): held while their fetch is in flight, then
		// kept live past the seq it answered at. A deleted outcome or ticket
		// stops scoring at once.
		if (this.passedHeld) {
			if (c.passed || c.deletedComment || c.deleted !== undefined) this.passedHeld.push(c);
		} else if (this.passedLoaded && c.seq > this.passedSeq) this.applyPassed(c);
		if (c.readyStatusId !== undefined) this.readyStatusId = c.readyStatusId;
		if (c.labels) {
			const have = new Set(this.labels.map((l) => l.id));
			this.labels = [...this.labels, ...c.labels.filter((l) => !have.has(l.id))];
		}
		return text;
	}

	// ── search: the server's full text, unioned with the instant title match ──

	/**
	 * Schedule a server search for `q`: 150 ms after typing stops, or (refresh)
	 * within a second (a second per page of hits) of a change to some ticket's text. Typing aborts
	 * the search in flight, so an old query's answer is never applied.
	 */
	private search(refresh: boolean) {
		const q = this.#q.trim().toLowerCase();
		// Id-shaped queries, including `AUTH-` on the way to one, match by id only.
		const server = q.length >= 2 && !idMatcher(q, this.prefixes);
		if (refresh) {
			if (!server || this.searchTimer !== undefined) return;
			if (this.searchAbort) {
				this.searchDirty = true;
				return;
			}
		} else {
			clearTimeout(this.searchTimer);
			this.searchTimer = undefined;
			this.searchAbort?.abort();
			this.searchAbort = null;
			this.searchDirty = false;
			this.searchFailed = false;
			if (!server) {
				this.searchHits = null;
				this.searchTooBroad = null;
				return;
			}
		}
		// A refresh re-reads every page (500 ids each), so wait a second per page.
		const pages = Math.ceil((this.searchHits?.ids.size ?? 0) / 500);
		this.searchTimer = setTimeout(() => this.runSearch(q), refresh ? 1000 * Math.max(1, pages) : 150);
	}

	private async runSearch(q: string) {
		this.searchTimer = undefined;
		const ac = new AbortController();
		this.searchAbort = ac;
		try {
			const ids = await this.backend.search(q, ac.signal);
			if (!ac.signal.aborted) {
				this.searchHits = { q, ids: new Set(ids) };
				this.searchFailed = false;
				this.searchTooBroad = null;
			}
		} catch (e) {
			// Too many matches is a prompt to keep typing, shown by the box, not a
			// failure. The board falls back to the local id/title match; earlier
			// hits are dropped rather than shown as if complete.
			if (e instanceof ApiError && e.code === 'too_broad') {
				if (!ac.signal.aborted) {
					this.searchTooBroad = q;
					this.searchHits = null;
				}
				return;
			}
			if (!ac.signal.aborted) this.searchTooBroad = null;
			// Toast once per query: live refreshes would repeat a lasting failure every second.
			if (!ac.signal.aborted && !this.searchFailed) {
				this.searchFailed = true;
				this.fail(e);
			}
		} finally {
			if (this.searchAbort === ac) {
				this.searchAbort = null;
				if (this.searchDirty) {
					this.searchDirty = false;
					this.search(true);
				}
			}
		}
	}

	/** Drop a deleted ticket; an open panel or full view on it closes. */
	private forget(n: number, remote: boolean) {
		if (!this.tickets.delete(n)) return;
		this.inflight.delete(n);
		this.pending.delete(n);
		this.touched.delete(n);
		if (this.selected === n) this.selected = null;
		if (this.open === n) {
			this.closeTicket();
			if (remote) toast(IdText, { componentProps: { n, after: ' was deleted' }, description: 'Someone else deleted the ticket you had open.' });
		}
	}

	private bump(n: number) {
		if (this.open === n) this.activity.set(n, (untrack(() => this.activity.get(n)) ?? 0) + 1);
	}

	// ── derived helpers ────────────────────────────────────────────────────

	satisfies(statusId: number) {
		const s = this.statusById.get(statusId);
		return !!s && (s.category === 'done' || s.category === 'cancelled' || !!s.satisfies_deps);
	}

	/** Open dependencies. `quiet` reads without tracking each dep (bulk counting). */
	blockedBy(t: Ticket, quiet = false): number[] {
		if (!t.depends_on?.length) return [];
		const read = () =>
			t.depends_on!.filter((d) => {
				const dep = this.tickets.get(d);
				return dep && !this.satisfies(dep.status_id);
			});
		return quiet ? untrack(read) : read();
	}

	/** Tickets that depend on n. */
	dependents(n: number): number[] {
		return this.tree.dependents.get(n) ?? [];
	}

	private buildTree(): Tree {
		const all = [...this.tickets.values()];
		const kids = new Map<number, number[]>();
		const dependents = new Map<number, number[]>();
		const containers = new Set<number>();
		for (const t of all) {
			if (t.parent && this.tickets.has(t.parent)) {
				push(kids, t.parent, t.n);
				if (!this.satisfies(t.status_id)) containers.add(t.parent);
			}
			for (const d of t.depends_on ?? []) push(dependents, d, t.n);
		}
		const progress = new Map<number, Progress>();
		for (const t of all) {
			if (kids.has(t.n) || !t.parent) continue; // count leaves under an epic only
			const cat = this.statusById.get(t.status_id)?.category ?? 'todo';
			for (const p of this.walkUp(t.n)) {
				let pr = progress.get(p);
				if (!pr) progress.set(p, (pr = { done: 0, active: 0, todo: 0, cancelled: 0, total: 0 }));
				pr[cat]++;
				pr.total++;
			}
		}
		for (const [n, pr] of progress) {
			const old = this.lastProgress.get(n);
			if (old && old.done === pr.done && old.active === pr.active && old.todo === pr.todo && old.cancelled === pr.cancelled)
				progress.set(n, old);
		}
		this.lastProgress = progress;
		return { kids, containers, progress, dependents };
	}

	/**
	 * Parent, grandparent, ... A visited set stops the walk: an optimistic
	 * parent edit can form a loop before the server's cycle check rejects it.
	 */
	private walkUp(n: number): number[] {
		const out: number[] = [];
		const seen = new Set([n]);
		let p = this.tickets.get(n)?.parent;
		while (p && !seen.has(p) && this.tickets.has(p)) {
			out.push(p);
			seen.add(p);
			p = this.tickets.get(p)?.parent;
		}
		return out;
	}

	/** n's ancestors, nearest first. */
	ancestors(n: number): number[] {
		void this.rev;
		return untrack(() => this.walkUp(n));
	}

	/** n and every ticket under it. */
	descendants(n: number): number[] {
		const kids = this.tree.kids;
		const out: number[] = [];
		const seen = new Set<number>();
		const stack = [n];
		while (stack.length) {
			const x = stack.pop()!;
			if (seen.has(x)) continue;
			seen.add(x);
			out.push(x);
			stack.push(...(kids.get(x) ?? []));
		}
		return out;
	}

	/**
	 * get_plan's waves, computed the way the engine does (engine/graph.go
	 * Plan): every descendant of root, satisfied ones set aside as done, the
	 * rest layered by Kahn's algorithm over open dependencies inside the set,
	 * ordered by id within a wave.
	 */
	plan(root: number): { waves: number[][]; done: number[] } {
		const kids = this.tree.kids;
		const deps = this.tree.dependents;
		return untrack(() => {
			const nodes: number[] = [];
			const seen = new Set([root]);
			const queue = [...(kids.get(root) ?? [])];
			while (queue.length) {
				const n = queue.shift()!;
				if (seen.has(n)) continue;
				seen.add(n);
				nodes.push(n);
				queue.push(...(kids.get(n) ?? []));
			}
			const done: number[] = [];
			const open: number[] = [];
			for (const n of nodes) {
				const t = this.tickets.get(n);
				if (t && this.satisfies(t.status_id)) done.push(n);
				else if (t) open.push(n);
			}
			const inSet = new Set(open);
			const indeg = new Map<number, number>();
			for (const n of open)
				for (const d of this.tickets.get(n)!.depends_on ?? []) if (inSet.has(d)) indeg.set(n, (indeg.get(n) ?? 0) + 1);
			const waves: number[][] = [];
			let frontier = open.filter((n) => !indeg.get(n)).sort((a, b) => a - b);
			while (frontier.length) {
				waves.push(frontier);
				const next: number[] = [];
				for (const n of frontier)
					for (const x of deps.get(n) ?? []) {
						if (!inSet.has(x)) continue;
						const k = indeg.get(x)! - 1;
						indeg.set(x, k);
						if (k === 0) next.push(x);
					}
				frontier = next.sort((a, b) => a - b);
			}
			return { waves, done: done.sort((a, b) => a - b) };
		});
	}

	/**
	 * The engine's `ready` (isReady): claimable and in the workspace's ready
	 * status, which is where claim_next takes work from by default.
	 */
	isReady(t: Ticket): boolean {
		return t.status_id === this.readyStatusId && this.claimable(t);
	}

	/** Has children: shown as an epic. */
	isEpic(n: number) {
		return this.tree.kids.has(n);
	}

	/** Has an unsatisfied child, so agents can't claim it. */
	isContainer(n: number) {
		return this.tree.containers.has(n);
	}

	children(n: number): number[] {
		return this.tree.kids.get(n) ?? [];
	}

	progress(n: number): Progress | undefined {
		return this.tree.progress.get(n);
	}

	/**
	 * Claimable in its current status (every status is a claim queue): not
	 * finished, not leased, no open dependency, no open child. The server
	 * additionally ties claim_next's default queue to the workspace's ready status.
	 */
	claimable(t: Ticket, quiet = false): boolean {
		const cat = this.statusById.get(t.status_id)?.category;
		if (cat === 'done' || cat === 'cancelled' || t.lease) return false;
		if (this.blockedBy(t, quiet).length) return false;
		return quiet ? !untrack(() => this.isContainer(t.n)) : !this.isContainer(t.n);
	}

	/**
	 * Start of the lease's current window: its last claim or heartbeat. The
	 * bar drains from there to expires_at, so a remounted card (virtual
	 * scroll) or a fresh page load lands at the same point.
	 */
	leaseStart(lease: { renewed_at: string }) {
		return Date.parse(lease.renewed_at);
	}

	isAgent(name?: string) {
		return !!name && /^(impl|review)-|bot$/.test(name);
	}

	// ── writes (optimistic) ────────────────────────────────────────────────

	async patch(n: number, patch: TicketPatch): Promise<boolean> {
		const prev = this.tickets.get(n);
		if (!prev) return false;
		if (!this.canWrite) {
			toast.error('Your token is read-only.', { description: 'Sign in with a write token to change tickets.' });
			return false;
		}
		let q = this.inflight.get(n);
		if (!q) {
			q = { server: prev, patches: [], version: Promise.resolve(prev.version) };
			this.inflight.set(n, q);
			this.pending.add(n);
		}
		// A label new to this page has no id until the server's copy arrives, so
		// the board can't show it and a label edit made meanwhile leaves it out.
		if (patch.labels !== undefined) {
			const unseen = (q.patches.findLast((p) => p.labels !== undefined)?.labels ?? []).filter(
				(name) => !this.labelByName.has(name) && !patch.labels!.includes(name)
			);
			if (unseen.length) patch = { ...patch, labels: [...patch.labels, ...unseen].sort() };
		}
		const opt = this.overlay(prev, patch);
		q.patches.push(patch);
		this.tickets.set(n, opt);
		this.rev++;
		// Send after the write before this one, with the version it produced.
		const before = q.version;
		let settle!: (v: number) => void;
		q.version = new Promise((r) => (settle = r));
		let sent = prev.version;
		try {
			sent = await before;
			// A history reset (or a delete) dropped this chain while the edit
			// waited: it belongs to the old history, so don't send it.
			if (this.inflight.get(n) !== q) {
				settle(sent);
				return false;
			}
			const t = await this.backend.update(n, sent, patch);
			settle(t.version);
			if (t.version >= q.server.version) q.server = t;
			// Our own text edit lands before its live change, which then looks unchanged.
			if (patch.title !== undefined || patch.body !== undefined) this.search(true);
			if (prev.lease && opt.status_id !== prev.status_id) {
				toast(IdText, {
					componentProps: { before: `Released ${prev.lease.holder}’s lease on `, n, after: '.' },
					description: 'A status change ends the lease; the agent will pick up other work.'
				});
			}
			return true;
		} catch (e) {
			// The server is unchanged: the next write sends what this one did.
			settle(sent);
			this.fail(e, n);
			return false;
		} finally {
			q.patches.splice(q.patches.indexOf(patch), 1);
			// Show the server's copy with the edits still saving (a failed one rolls back).
			if (this.inflight.get(n) === q) {
				this.tickets.set(n, this.withEdits(q));
				if (!q.patches.length) {
					this.inflight.delete(n);
					this.pending.delete(n);
				}
			}
			this.rev++;
		}
	}

	/** `t` with a pending edit applied, as the board shows it before the server answers. */
	private overlay(t: Ticket, patch: TicketPatch): Ticket {
		const opt: Ticket = { ...t };
		if (patch.title !== undefined) opt.title = patch.title;
		if (patch.body !== undefined) opt.body = patch.body;
		if (patch.priority !== undefined) opt.priority = patch.priority;
		if (patch.assignee !== undefined) opt.assignee = patch.assignee || undefined;
		if (patch.depends_on !== undefined) opt.depends_on = patch.depends_on;
		if (patch.parent !== undefined) opt.parent = patch.parent || undefined;
		if (patch.labels !== undefined) {
			opt.labels = patch.labels
				.map((name) => this.labelByName.get(name)?.id)
				.filter((x): x is number => x !== undefined);
		}
		if (patch.status_id !== undefined && patch.status_id !== t.status_id) {
			opt.status_id = patch.status_id;
			opt.lease = undefined;
		}
		return opt;
	}

	/** A ticket's server copy with its unsaved edits on top. */
	private withEdits(q: { server: Ticket; patches: TicketPatch[] }): Ticket {
		return q.patches.reduce((t, p) => this.overlay(t, p), q.server);
	}

	async create(fields: TicketPatch & { title: string }) {
		try {
			const t = await this.backend.create(fields);
			this.tickets.set(t.n, t);
			this.rev++;
			this.search(true);
			toast.success(IdText, {
				componentProps: { before: 'Created ', n: t.n },
				description: t.title,
				action: { label: 'Open', onClick: () => this.openTicket(t.n) }
			});
			return t;
		} catch (e) {
			this.fail(e);
			return null;
		}
	}

	async release(n: number) {
		try {
			const t = await this.backend.release(n);
			this.tickets.set(n, t);
			this.rev++;
		} catch (e) {
			this.fail(e, n);
		}
	}

	/** Permanently delete a ticket (admin). Not optimistic: it waits for the server. */
	async deleteTicket(n: number) {
		const t = this.tickets.get(n);
		if (!t) return false;
		try {
			await this.backend.deleteTicket(n, t.version);
			this.forget(n, false);
			this.rev++;
			toast.success(IdText, { componentProps: { before: 'Deleted ', n }, description: t.title });
			return true;
		} catch (e) {
			this.fail(e, n);
			return false;
		}
	}

	/** Permanently delete a comment (your own, or any as admin). */
	async deleteComment(n: number, id: number) {
		try {
			await this.backend.deleteComment(n, id);
			this.bump(n);
			return true;
		} catch (e) {
			this.fail(e, n);
			return false;
		}
	}

	/** Upload files to ticket n, one after another; stops at the first failure. */
	async attach(n: number, files: Iterable<File>) {
		try {
			for (const f of files) await this.backend.attach(n, f);
			return true;
		} catch (e) {
			this.fail(e, n);
			return false;
		} finally {
			this.bump(n);
		}
	}

	/** Remove an attachment (any writer may). */
	async removeAttachment(n: number, id: number) {
		try {
			await this.backend.removeAttachment(n, id);
			this.bump(n);
			return true;
		} catch (e) {
			this.fail(e, n);
			return false;
		}
	}

	// ── projects ───────────────────────────────────────────────────────────

	/** Take the workspace's projects; a remembered project that is gone falls back to all. */
	private setProjects(ps: Project[]) {
		this.projects = ps;
		if (this.currentProject !== null && !ps.some((p) => p.id === this.currentProject)) this.showProject(null);
	}

	/** Show one project's tickets (null: every project), remembered in this browser. */
	showProject(id: number | null) {
		this.currentProject = id;
		// An epic from another project would leave the views empty.
		const epic = this.epicFilter !== null ? this.tickets.get(this.epicFilter) : undefined;
		if (id !== null && epic && epic.project !== id) this.epicFilter = null;
		if (this.shared) return; // a shared view's project lives in the URL
		try {
			if (id === null) localStorage.removeItem(CURRENT_PROJECT);
			else localStorage.setItem(CURRENT_PROJECT, String(id));
		} catch {
			// storage unavailable: every project is the default
		}
	}

	async createProject(prefix: string, name: string) {
		try {
			this.setProjects(await this.backend.createProject(prefix, name));
			const p = this.projects.find((x) => x.prefix === prefix.trim().toUpperCase());
			toast.success(`Created ${p?.prefix ?? prefix}`, { description: 'Its tickets will be numbered ' + (p?.prefix ?? prefix) + '-1, -2, ...' });
			return p ?? null;
		} catch (e) {
			this.fail(e);
			return null;
		}
	}

	async updateProject(id: number, patch: { prefix?: string; name?: string }) {
		try {
			this.setProjects(await this.backend.updateProject(id, patch));
			return true;
		} catch (e) {
			this.fail(e);
			return false;
		}
	}

	async deleteProject(id: number) {
		const p = this.projectById.get(id);
		try {
			this.setProjects(await this.backend.deleteProject(id));
			toast.success(`Deleted ${p?.prefix ?? 'the project'}`);
			return true;
		} catch (e) {
			this.fail(e);
			return false;
		}
	}

	async saveStatuses(next: Status[]) {
		try {
			this.statuses = await this.backend.putStatuses(next);
			this.rev++;
			toast.success('Statuses saved');
			return true;
		} catch (e) {
			this.fail(e);
			return false;
		}
	}

	fail(e: unknown, n?: number) {
		if (e instanceof ApiError) {
			toast.error(e.message, { description: e.hint });
			if (e.code === 'version_conflict' && n !== undefined) this.bump(n);
			if (e.code === 'unauthorized') this.link = 'signed-out';
		} else {
			if (n) toast.error(IdText, { componentProps: { before: 'Could not save ', n, after: '.' }, description: String(e) });
			else toast.error('Something went wrong.', { description: String(e) });
		}
	}

	// ── board actions ──────────────────────────────────────────────────────

	/**
	 * Open a ticket. Without a view it keeps the current one when a ticket is
	 * already open (a ref followed inside the full view stays full) and uses
	 * the side panel otherwise.
	 */
	openTicket(n: number, view?: 'panel' | 'full') {
		if (view) this.view = view;
		else if (this.open === null) this.view = 'panel';
		this.selected = n;
		this.open = n;
	}

	closeTicket() {
		this.open = null;
	}

	/** Expand the open ticket to the full view, or collapse it to the side panel. */
	toggleView() {
		if (this.open === null) return;
		this.view = this.view === 'full' ? 'panel' : 'full';
	}

	rememberView(v: View) {
		this.lastView = v;
		try {
			localStorage.setItem(LAST_VIEW, v);
		} catch {
			// storage unavailable: board is the default
		}
	}

	/** Move a ticket to another status (drag, keyboard, status menu). */
	async moveTo(n: number, statusId: number, from?: DOMRect) {
		const t = this.tickets.get(n);
		if (!t || t.status_id === statusId) return;
		const done = this.patch(n, { status_id: statusId });
		if (from) {
			await tick();
			fly(new Map([[n, from]]));
		}
		await done;
	}

	/** Move the selected ticket one status left/right in board order. */
	step(n: number, dir: -1 | 1) {
		const t = this.tickets.get(n);
		if (!t) return;
		const i = this.ordered.findIndex((s) => s.id === t.status_id);
		const next = this.ordered[i + dir];
		if (!next) return;
		this.moveTo(n, next.id, cards.get(n)?.getBoundingClientRect());
	}

	/** Add or remove a label from the board filter (Labels menu and label chips). */
	toggleLabel(id: number) {
		this.labelFilter = this.labelFilter.includes(id)
			? this.labelFilter.filter((x) => x !== id)
			: [...this.labelFilter, id];
	}

	/** What `restoreFilters` reads back: only what is set, labels by name (ids are per session). */
	private storedFilters(): StoredFilters {
		const f: StoredFilters = {};
		if (this.priorityFilter !== null) f.priority = this.priorityFilter;
		if (this.assigneeFilter !== null) f.assignee = this.assigneeFilter;
		if (this.reporterFilter !== null && this.reporterFilter === this.me) f.reportedByMe = true;
		else if (this.reporterFilter !== null) f.reporter = this.reporterFilter;
		const labels = this.labelFilter.map((id) => this.labelById.get(id)?.name).filter((n): n is string => !!n);
		if (labels.length) f.labels = labels;
		if (this.epicFilter !== null) f.epic = this.epicFilter;
		if (this.hideEpics) f.hideEpics = true;
		if (this.listSort !== 'priority') f.sort = this.listSort;
		return f;
	}

	private saveFilters() {
		if (this.shared) return; // a shared view's filters live in the URL (T-233)
		const f = JSON.stringify(this.storedFilters());
		try {
			if (f === '{}') localStorage.removeItem(FILTERS + this.workspace);
			else localStorage.setItem(FILTERS + this.workspace, f);
		} catch {
			// storage unavailable: filters start clear
		}
	}

	/** At load: the filters this browser last used on this workspace; whatever no longer exists is dropped. */
	private restoreFilters() {
		let f: StoredFilters;
		try {
			f = JSON.parse(localStorage.getItem(FILTERS + this.workspace) ?? '{}');
		} catch {
			return;
		}
		if (typeof f !== 'object' || f === null) return;
		if (typeof f.priority === 'number' && f.priority >= 0 && f.priority <= 3) this.priorityFilter = f.priority;
		if (typeof f.assignee === 'string' && (f.assignee === '' || f.assignee === this.me || this.members.includes(f.assignee))) this.assigneeFilter = f.assignee;
		if (f.reportedByMe === true) this.reporterFilter = this.me;
		else if (typeof f.reporter === 'string' && f.reporter) this.reporterFilter = f.reporter;
		if (Array.isArray(f.labels)) {
			this.labelFilter = f.labels.map((n) => this.labelByName.get(n)?.id).filter((id): id is number => id !== undefined);
		}
		const epic = typeof f.epic === 'number' ? this.tickets.get(f.epic) : undefined;
		if (epic && (this.currentProject === null || epic.project === this.currentProject)) this.epicFilter = epic.n;
		if (f.hideEpics === true) this.hideEpics = true;
		if (f.sort === 'updated' || f.sort === 'id') this.listSort = f.sort;
	}

	// ── shared views (T-233) ───────────────────────────────────────────────

	/** The view's filters as a shared view: names, not the UI's numbers. The list's sort only `withSort`. */
	shareState(withSort = true): Shared {
		const s: Shared = {};
		const project = this.currentProject !== null ? this.projectById.get(this.currentProject) : undefined;
		if (project) s.project = project.prefix;
		const q = this.q.trim();
		if (q) s.q = q;
		const labels = this.labelFilter.map((id) => this.labelById.get(id)?.name).filter((n): n is string => !!n);
		if (labels.length) s.labels = labels;
		if (this.assigneeFilter !== null) s.assignee = this.assigneeFilter;
		if (this.reporterFilter !== null) s.reporter = this.reporterFilter;
		if (this.priorityFilter !== null) s.priority = this.priorityFilter;
		const epic = this.epicFilter !== null ? fmtId(this.epicFilter) : '';
		if (epic) s.epic = epic;
		if (this.hideEpics) s.hideEpics = true;
		if (withSort && this.listSort !== 'priority') s.sort = this.listSort;
		return s;
	}

	/** In shared-filters mode, the URL's query string: the filters, or `?shared=1` when none is set. */
	shareQuery = $derived(toQuery(this.shareState(), true));

	/** A view's URL: carries the shared filters while the mode is on, so switching views keeps them. */
	viewHref(path: string): string {
		return path + (this.shared ? this.shareQuery : '');
	}

	/** The reporter filter's label: a shared link can name someone else (T-233). */
	reporterLabel = $derived(
		this.reporterFilter === null || this.reporterFilter === this.me ? 'Reported by me' : `Reported by ${this.nameOf(this.reporterFilter)}`
	);

	/** The view a path shows: a fresh /tickets/AUTH-n draws the last view behind it. */
	viewPathOf(pathname: string): string {
		return pathname.startsWith('/tickets/') ? `/${this.lastView}` : pathname;
	}

	/** Copy Link: the view's URL with its filters (the list's sort only on /list). */
	/** `from` is the clicked control: the fallback copies next to it, so a sheet's focus trap can't steal the selection. */
	async copyShareLink(pathname: string, from?: HTMLElement) {
		const path = this.viewPathOf(pathname);
		const query = toQuery(this.shareState(path === '/list'));
		const url = location.origin + path + query;
		let ok = false;
		try {
			await navigator.clipboard.writeText(url);
			ok = true;
		} catch {
			// No clipboard API outside a secure context: the old way.
			const ta = document.createElement('textarea');
			ta.value = url;
			ta.setAttribute('readonly', '');
			ta.style.cssText = 'position:fixed;top:0;left:0;opacity:0';
			(from?.parentNode ?? document.body).appendChild(ta);
			ta.select();
			try {
				ok = document.activeElement === ta && document.execCommand('copy');
			} catch {
				ok = false;
			}
			ta.remove();
			from?.focus();
		}
		if (!ok) toast.error('Could not copy the link', { description: url });
		else if (!query) toast.success('Link copied', { description: 'No filters are set: it opens each person’s own board.' });
		else toast.success('Link copied', { description: 'It opens this view’s filters without changing anyone’s saved ones.' });
	}

	/** Someone a link may name: a member, anyone the directory knows, or anyone a ticket names. */
	private knownPrincipal(p: string, ticketField: 'assignee' | 'reporter'): boolean {
		if (p === this.me || this.members.includes(p) || this.people.some((x) => x.principal === p)) return true;
		if (ticketField === 'assignee' && this.assignees.includes(p)) return true;
		for (const t of this.tickets.values()) if (t[ticketField] === p) return true;
		return false;
	}

	/**
	 * Enter (or re-read) shared-filters mode with a link's filters. The state is
	 * the whole view: what the link leaves out is at its default. What doesn't
	 * exist in this workspace is dropped, and one toast names it.
	 */
	applyShared(s: Shared, bad: string[] = []) {
		const ignored = [...bad];
		this.shared = true;
		const project = s.project ? this.projects.find((p) => p.prefix === s.project!.toUpperCase()) : undefined;
		if (s.project && !project) ignored.push(`project ${s.project}`);
		this.currentProject = project?.id ?? null;
		if (this.q !== (s.q ?? '')) this.q = s.q ?? '';
		const labels: number[] = [];
		for (const name of s.labels ?? []) {
			const id = this.labelByName.get(name)?.id;
			if (id === undefined) ignored.push(`label ${name}`);
			else labels.push(id);
		}
		this.labelFilter = labels;
		this.assigneeFilter = null;
		if (s.assignee !== undefined) {
			if (s.assignee === '' || this.knownPrincipal(s.assignee, 'assignee')) this.assigneeFilter = s.assignee;
			else ignored.push(`person ${s.assignee}`);
		}
		this.reporterFilter = null;
		if (s.reporter !== undefined) {
			if (this.knownPrincipal(s.reporter, 'reporter')) this.reporterFilter = s.reporter;
			else ignored.push(`person ${s.reporter}`);
		}
		this.priorityFilter = s.priority ?? null;
		this.epicFilter = null;
		if (s.epic) {
			const n = parseId(s.epic);
			const epic = n !== undefined ? this.tickets.get(n) : undefined;
			if (epic && (project === undefined || epic.project === project.id)) this.epicFilter = epic.n;
			else ignored.push(`epic ${s.epic}`);
		}
		this.hideEpics = s.hideEpics === true;
		this.listSort = s.sort ?? 'priority';
		if (ignored.length) toast('Some of the link’s filters don’t exist here', { description: `Ignored: ${ignored.join(', ')}.` });
	}

	/** ✕ on the banner (or a bare URL): leave the shared view; this browser's own filters and project come back. */
	leaveShared() {
		this.shared = false;
		this.clearFilters();
		this.listSort = 'priority';
		const p = storedProject();
		this.currentProject = p !== null && this.projectById.has(p) ? p : null;
		this.restoreFilters();
	}

	/** Keep these: the shared filters (as edited) become this browser's own, and the mode ends. */
	keepShared() {
		this.shared = false; // the saveFilters effect then saves them
		this.showProject(this.currentProject);
	}

	clearFilters() {
		this.q = '';
		this.labelFilter = [];
		this.assigneeFilter = null;
		this.reporterFilter = null;
		this.priorityFilter = null;
		this.epicFilter = null;
		this.hideEpics = false;
	}

	// ── simulator (mock only) ──────────────────────────────────────────────

	// No-ops against a real server: there are no simulated agents to pace or
	// pause, and a local "paused" flag would misstate what real agents do.
	setSpeed(x: number) {
		if (!this.mock) return;
		this.mock.setSpeed(x);
		this.sim.speed = x;
	}
	setPaused(p: boolean) {
		if (!this.mock) return;
		this.mock.setPaused(p);
		this.sim.paused = p;
	}
}

export const board = new BoardStore();
