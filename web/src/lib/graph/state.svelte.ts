// Graph view options. A module singleton so they survive leaving the view;
// TicketDetail reads it for the graph-only actions in the panel.

// The view options (not focus, scope or per-epic overrides: those are
// navigation) are remembered across reloads.
const KEY = 'cutie.graphView';
type Options = { depth: number; showDone: boolean; showBacklog: boolean; critical: boolean };
const DEFAULTS: Options = { depth: 2, showDone: false, showBacklog: true, critical: false };

/** The stored options; anything missing or malformed falls back to its default. */
function stored(): Options {
	try {
		const v: unknown = JSON.parse(localStorage.getItem(KEY) ?? 'null');
		if (!v || typeof v !== 'object') return DEFAULTS;
		const o = v as Record<string, unknown>;
		const bool = (k: 'showDone' | 'showBacklog' | 'critical') => (typeof o[k] === 'boolean' ? o[k] : DEFAULTS[k]);
		return {
			depth: o.depth === 1 || o.depth === 2 || o.depth === 3 ? o.depth : DEFAULTS.depth,
			showDone: bool('showDone'),
			showBacklog: bool('showBacklog'),
			critical: bool('critical')
		};
	} catch {
		return DEFAULTS;
	}
}

const initial = stored();

class GraphState {
	/** Levels of epics drawn open. */
	depth = $state(initial.depth);
	/** Per-epic open/closed choices that override `depth`. */
	override = $state.raw(new Map<number, boolean>());
	showDone = $state(initial.showDone);
	/** Draw the backlog: todo statuses ahead of the workspace's ready status. */
	showBacklog = $state(initial.showBacklog);
	critical = $state(initial.critical);
	/** Show only this ticket's dependency chain (and its subtree). */
	focus = $state<number | null>(null);
	/** The graph is on screen (the panel shows its actions only then). */
	mounted = $state(false);
	/** Epics currently drawn as open trays. */
	open = $state.raw(new Set<number>());
	/** Epics with visible tickets: open trays, and collapsed ones that can open. */
	expandable = $state.raw(new Set<number>());

	setDepth(d: number) {
		this.depth = d;
		this.override = new Map();
		this.save();
	}

	setDone(on: boolean) {
		this.showDone = on;
		this.save();
	}

	setBacklog(on: boolean) {
		this.showBacklog = on;
		this.save();
	}

	setCritical(on: boolean) {
		this.critical = on;
		this.save();
	}

	private save() {
		const o: Options = { depth: this.depth, showDone: this.showDone, showBacklog: this.showBacklog, critical: this.critical };
		try {
			localStorage.setItem(KEY, JSON.stringify(o));
		} catch {
			// storage unavailable: the options last until reload
		}
	}

	toggle(n: number) {
		const m = new Map(this.override);
		m.set(n, !this.open.has(n));
		this.override = m;
	}

	/** Open every epic above n, so a ticket picked elsewhere is visible. */
	reveal(ancestors: number[]) {
		if (ancestors.every((a) => this.open.has(a))) return;
		const m = new Map(this.override);
		for (const a of ancestors) m.set(a, true);
		this.override = m;
	}
}

export const graph = new GraphState();
