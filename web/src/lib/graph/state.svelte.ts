// Graph view options. A module singleton so they survive leaving the view;
// TicketDetail reads it for the graph-only actions in the panel.
class GraphState {
	/** Levels of epics drawn open. */
	depth = $state(2);
	/** Per-epic open/closed choices that override `depth`. */
	override = $state.raw(new Map<number, boolean>());
	showDone = $state(false);
	critical = $state(false);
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
