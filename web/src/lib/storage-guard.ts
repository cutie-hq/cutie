/**
 * When the browser blocks site data, merely reading `window.localStorage`
 * throws (or, with storage disabled, gives null). mode-watcher reads it
 * unguarded while its modules load, which would leave the whole app blank.
 * So, before anything else loads (hooks.client.ts), probe it once and, if it
 * is unusable, put a storage that lives in memory in its place: preferences
 * last until reload. Code that must say whether something survives a reload
 * (drafts) checks `blocked`.
 */

function probe(): boolean {
	try {
		return !window.localStorage;
	} catch {
		return true;
	}
}

/** Site storage is unusable; `localStorage` is an in-memory stand-in. */
export const blocked = probe();

if (blocked) {
	const m = new Map<string, string>();
	const memory: Storage = {
		get length() {
			return m.size;
		},
		key: (i) => [...m.keys()][i] ?? null,
		getItem: (k) => m.get(String(k)) ?? null,
		setItem: (k, v) => void m.set(String(k), String(v)),
		removeItem: (k) => void m.delete(String(k)),
		clear: () => m.clear()
	};
	Object.defineProperty(window, 'localStorage', { value: memory, configurable: true });
}
