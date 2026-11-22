import { untrack } from 'svelte';
import { SvelteMap } from 'svelte/reactivity';
import { board, Keyed } from './store.svelte';
import { fmtId, parseId } from './types';
import * as stash from './stash';

/** The ticket fields edited with explicit Save / Cancel. */
export type DraftField = 'title' | 'body';

/** An unsaved edit: the text being typed and the saved value it started from. */
export class Draft {
	value = $state('');
	/** The field's saved value when editing began; Save sends only while the field still has it. */
	base = $state('');
	/** It differs from where it started: an edit opened and left as it was is not unsaved work. */
	changed = $derived.by(() => this.value !== this.base);
	/** Restored from storage and not yet compared with the field (that waits for the field's value). */
	restored = $state(false);
	/** Restored, but the field changed since: shown behind a banner, never opened over the newer value. */
	parked = $state(false);
	/** When a restored draft was last stored (0: started in this tab). */
	from = 0;
	constructor(base: string) {
		this.base = base;
		this.value = base;
	}
}

type Entry = Partial<Record<DraftField, Draft>>;

// Stored by ticket id: the UI's numbers are interned per page load.
export const editForm = (n: number, f: DraftField) => `edit:${fmtId(n)}:${f}`;
export const commentForm = (n: number) => `comment:${fmtId(n)}`;
export const NEW_TICKET = 'new-ticket';

/**
 * Unsaved title and description edits, per ticket. They outlive the ticket
 * view (switching tickets, panel ↔ full view, closing) and, through
 * `stash`, a reload; they end on Save or Cancel. Per-key signals: a card
 * asking "do I have a draft?" re-runs only when its own answer changes;
 * typing touches only `Draft.value` (and `changed`, when it flips).
 *
 * Also the per-ticket comment drafts, which need no base: their text
 * exists nowhere else.
 */
class Drafts {
	#k = new Keyed<Entry>();
	#open = new Set<number>();
	#comments = new SvelteMap<number, string>();
	#booted = false;
	#storedNewTicket: stash.Stored | undefined;
	/** The Create ticket dialog holds unsaved text. Not reactive: for the sign-out notice. */
	newTicket = false;

	/** Load this principal's stored drafts (once, when the board is ready). */
	boot() {
		if (this.#booted) return;
		this.#booted = true;
		const live = (id: string) => {
			const n = parseId(id);
			return n !== undefined && board.tickets.has(n);
		};
		const stored = stash.init(board.workspace, board.me, live);
		this.#storedNewTicket = stored.get(NEW_TICKET);
		this.newTicket = !!this.#storedNewTicket;
		for (const [form, rec] of stored) {
			const m = stash.FORM.exec(form);
			const n = m?.[2] ? parseId(m[2]) : undefined;
			if (!m || n === undefined) continue;
			if (m[1] === 'comment') {
				if (typeof rec.value === 'string' && rec.value.trim()) this.#comments.set(n, rec.value);
				continue;
			}
			if (typeof rec.value !== 'string' || typeof rec.base !== 'string' || rec.value === rec.base) continue;
			const d = new Draft(rec.base);
			d.value = rec.value;
			d.restored = true;
			d.from = rec.at;
			if (m[1] !== 'edit' || !m[3]) continue;
			this.#k.set(n, { ...this.#k.get(n), [m[3] as DraftField]: d });
			this.#open.add(n);
		}
	}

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
		this.#store(n, f, d);
		return d;
	}

	/** Type into a draft. */
	edit(n: number, f: DraftField, v: string) {
		const d = this.get(n, f);
		if (!d) return;
		d.value = v;
		this.#store(n, f, d);
	}

	/** Take the field's current value as the new base: the user chose to carry on from it. */
	rebase(n: number, f: DraftField, base: string) {
		const d = this.get(n, f);
		if (!d) return;
		d.base = base;
		d.parked = false;
		d.restored = false;
		this.#store(n, f, d);
	}

	/** Stored while it holds changes; an edit typed back to its base is nothing to keep. */
	#store(n: number, f: DraftField, d: Draft) {
		if (d.changed) stash.put(editForm(n, f), { base: d.base, value: d.value });
		else stash.drop(editForm(n, f));
	}

	close(n: number, f: DraftField) {
		const cur = this.#k.get(n);
		if (!cur?.[f]) return;
		stash.drop(editForm(n, f));
		const rest: Entry = { ...cur };
		delete rest[f];
		if (rest.title || rest.body) {
			this.#k.set(n, rest);
		} else {
			this.#k.delete(n);
			this.#open.delete(n);
		}
	}

	/** Tickets still on the board that hold a changed draft. Not reactive: for the leave and sign-out notices. */
	tickets(): number[] {
		return untrack(() => [...this.#open].filter((n) => board.tickets.has(n) && this.has(n)));
	}

	/** Tickets with an unposted comment. Not reactive: for the sign-out notice. */
	commented(): number[] {
		return untrack(() => [...this.#comments.keys()].filter((n) => board.tickets.has(n)));
	}

	comment(n: number): string {
		return this.#comments.get(n) ?? '';
	}

	setComment(n: number, v: string) {
		if (v.trim()) {
			this.#comments.set(n, v);
			stash.put(commentForm(n), { value: v });
		} else {
			this.#comments.delete(n);
			stash.drop(commentForm(n));
		}
	}

	/** The new-ticket draft found in storage at boot, handed over once (the dialog keeps it from then on). */
	takeNewTicket(): stash.Stored | undefined {
		const r = this.#storedNewTicket;
		this.#storedNewTicket = undefined;
		return r;
	}

	/** Store the Create ticket form while its title or body holds text; forget it when both are blank. */
	setNewTicket(data: { project: string; title: string; body: string; status: string; priority: number; labels: string[] }) {
		this.newTicket = !!(data.title.trim() || data.body.trim());
		if (this.newTicket) stash.put(NEW_TICKET, data);
		else stash.drop(NEW_TICKET);
	}

	/** Discard every draft in this tab (signing out; `stash.clearPrincipal` empties storage). */
	clear() {
		for (const n of this.#open) this.#k.delete(n);
		this.#open.clear();
		this.#comments.clear();
		this.#storedNewTicket = undefined;
		this.newTicket = false;
	}
}

export const drafts = new Drafts();
