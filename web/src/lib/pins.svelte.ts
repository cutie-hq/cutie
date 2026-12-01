import { board } from '$lib/store.svelte';

// Pinned labels: one person's quick filters, kept in this browser like the
// graph view options. They are view state, not workspace data, so the server
// never sees them. Keyed by workspace, since labels belong to one; stored by
// name, since the UI's label ids are interned per page load.
const KEY = 'cutie.pinnedLabels';
type Stored = Record<string, string[]>;

/** The stored pins; anything malformed falls back to none. */
function stored(): Stored {
	try {
		const v: unknown = JSON.parse(localStorage.getItem(KEY) ?? 'null');
		if (!v || typeof v !== 'object' || Array.isArray(v)) return {};
		const out: Stored = {};
		for (const [ws, names] of Object.entries(v)) {
			if (Array.isArray(names)) out[ws] = [...new Set(names.filter((x): x is string => typeof x === 'string' && x !== ''))];
		}
		return out;
	} catch {
		return {};
	}
}

class Pins {
	#all = $state.raw<Stored>(stored());

	/** This workspace's pins, in the order they were pinned (including any not in its labels). */
	names = $derived(this.#all[board.workspace] ?? []);
	/** The pins that are labels in this workspace, as the board knows them. */
	labels = $derived(this.names.flatMap((name) => board.labelByName.get(name) ?? []));

	has(name: string) {
		return this.names.includes(name);
	}

	toggle(name: string) {
		this.set(this.has(name) ? this.names.filter((x) => x !== name) : [...this.names, name]);
	}

	unpin(name: string) {
		this.set(this.names.filter((x) => x !== name));
	}

	private set(names: string[]) {
		const all = { ...this.#all };
		if (names.length) all[board.workspace] = names;
		else delete all[board.workspace];
		this.#all = all;
		try {
			localStorage.setItem(KEY, JSON.stringify(all));
		} catch {
			// storage unavailable: the pins last until reload
		}
	}

	/** Another tab changed the pins. */
	reload() {
		this.#all = stored();
	}
}

export const pins = new Pins();

if (typeof window !== 'undefined') {
	window.addEventListener('storage', (e) => {
		if (e.key === KEY || e.key === null) pins.reload();
	});
}
