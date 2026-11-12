// Ticket ids. The server names a ticket by its project's prefix and number
// (AUTH-12); the UI keys tickets by a small number of its own, interned here
// the way labels are. The registry outlives a snapshot reload, so a number
// the store holds (the open ticket, a filter) keeps naming the same ticket.
// A ticket's id never changes (a prefix is fixed once it has issued ids), so
// lookups need no reactivity.

const byId = new Map<string, number>();
const idOf: string[] = [''];

/** "auth-07" → "AUTH-7"; undefined when it isn't shaped like an id. */
function canonical(id: string): string | undefined {
	const m = /^([a-z][a-z0-9]*)-0*([1-9]\d*)$/i.exec(id.trim());
	return m ? `${m[1].toUpperCase()}-${m[2]}` : undefined;
}

/** The UI's number for a ticket id, assigned on first sight. */
export function internId(id: string): number {
	const key = canonical(id) ?? id;
	let n = byId.get(key);
	if (n === undefined) {
		n = idOf.length;
		idOf.push(key);
		byId.set(key, n);
	}
	return n;
}

/** A ticket's id, e.g. AUTH-12 ("" for a number the board never saw). */
export const fmtId = (n: number) => idOf[n] ?? '';

/** "AUTH-12" (any case) → the UI's number, when the board has seen it; anything else → undefined. */
export function parseId(id: string | undefined | null): number | undefined {
	const key = id ? canonical(id) : undefined;
	return key ? byId.get(key) : undefined;
}

/**
 * A linked id (/tickets/AUTH-12) → the UI's number. A well-formed id the
 * board hasn't seen (deleted, a typo) is interned, so the full view can say
 * it wasn't found; anything else → undefined.
 */
export function linkedId(id: string | undefined): number | undefined {
	const key = id ? canonical(id) : undefined;
	return key ? internId(key) : undefined;
}

/** "AUTH-12" → "AUTH". */
export const prefixOf = (id: string) => id.slice(0, id.indexOf('-'));

/**
 * A query shaped like a ticket id matches by id only: digits (`39`, any
 * project), or a known prefix followed by a dash or digits (`AUTH-`, `auth-3`,
 * `auth3`). Returns a matcher over the UI's numbers, or undefined for any
 * other query (a plain word, even a prefix on its own, is a text search).
 */
export function idMatcher(q: string, prefixes: readonly string[]): ((n: number) => boolean) | undefined {
	const s = q.trim().toUpperCase();
	const num = (n: number) => fmtId(n).slice(fmtId(n).indexOf('-') + 1);
	if (/^\d+$/.test(s)) return (n) => num(n).startsWith(s);
	// Longest first, so WEB2 wins over WEB for "WEB23".
	for (const p of [...prefixes].sort((a, b) => b.length - a.length)) {
		if (!s.startsWith(p)) continue;
		const rest = s.slice(p.length);
		const m = /^(-\d*|\d+)$/.exec(rest);
		if (!m) continue;
		const digits = rest.replace('-', '');
		return (n) => {
			const id = fmtId(n);
			return id.startsWith(p + '-') && num(n).startsWith(digits);
		};
	}
	return undefined;
}
