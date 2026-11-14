import { untrack } from 'svelte';
import { board, Keyed } from './store.svelte';

/** The ticket fields edited with explicit Save / Cancel. */
export type DraftField = 'title' | 'body';

/** An unsaved edit: the text being typed and the saved value it started from. */
export class Draft {
	value = $state('');
	/** It differs from where it started: an edit opened and left as it was is not unsaved work. */
	changed = $derived.by(() => this.value !== this.base);
	constructor(readonly base: string) {
		this.value = base;
	}
}

type Entry = Partial<Record<DraftField, Draft>>;

/**
 * Unsaved title and description edits, per ticket, for the browser session.
 * They outlive the ticket view (switching tickets, panel ↔ full view,
 * closing) and end only on Save or Cancel. Per-key signals: a card asking
 * "do I have a draft?" re-runs only when its own answer changes; typing
 * touches only `Draft.value` (and `changed`, when it flips).
 */
class Drafts {
	#k = new Keyed<Entry>();
	#open = new Set<number>();

	get(n: number, f: DraftField): Draft | undefined {
		return this.#k.get(n)?.[f];
	}

	/** The ticket holds a draft with changes typed into it. */
	has(n: number) {
		const e = this.#k.get(n);
		return !!(e?.title?.changed || e?.body?.changed);
	}

	/** Open a draft of `f` starting from its saved value (or return the open one). */
	open(n: number, f: DraftField, base: string): Draft {
		return this.get(n, f) ?? this.restore(n, f, new Draft(base));
	}

	/** Put a draft back, e.g. after a save that failed. */
	restore(n: number, f: DraftField, d: Draft): Draft {
		this.#k.set(n, { ...this.#k.get(n), [f]: d });
		this.#open.add(n);
		return d;
	}

	close(n: number, f: DraftField) {
		const cur = this.#k.get(n);
		if (!cur?.[f]) return;
		const rest: Entry = { ...cur };
		delete rest[f];
		if (rest.title || rest.body) {
			this.#k.set(n, rest);
		} else {
			this.#k.delete(n);
			this.#open.delete(n);
		}
	}

	/** Tickets still on the board that hold a changed draft. Not reactive: for the leave, sign-out and unload notices. */
	tickets(): number[] {
		return untrack(() => [...this.#open].filter((n) => board.tickets.has(n) && this.has(n)));
	}

	/** Discard every draft (signing out). */
	clear() {
		for (const n of this.#open) this.#k.delete(n);
		this.#open.clear();
	}
}

export const drafts = new Drafts();
