import { SvelteMap } from 'svelte/reactivity';
import { blocked } from '$lib/storage-guard';

/**
 * Unsaved drafts kept in this browser's localStorage, so a reload or a
 * closed tab doesn't lose them. One key per draft, scoped to the workspace
 * and the signed-in principal:
 *
 *   cutie.draft:<workspace>:<principal>:<form>
 *
 * where <form> is `new-ticket`, `comment:<id>`, `edit:<id>:title` or
 * `edit:<id>:body`, by the ticket's id (AUTH-12): the UI's ticket numbers
 * are interned per page load, so they can't name a ticket across reloads. Writes are debounced and flushed when the page hides.
 * Every access tolerates a missing or full storage: such a draft stays in
 * memory only, and `unkept` says so (the unload prompt covers it). Two tabs
 * on the same draft: the last write wins.
 */

/** A draft's fields as stored, plus `at`: when it was last written (epoch ms). */
export type Stored = Record<string, unknown> & { at: number };
type Data = Record<string, string | number | string[]>;

const PREFIX = 'cutie.draft:';
/** Characters of text per draft; a bigger draft is kept in memory only (localStorage is ~5 MB per origin). */
export const CAP = 512 * 1024;
const DELAY = 300;
/** The forms this build stores: [, kind, ticket id, field]. */
export const FORM = /^(new-ticket|comment|edit)(?::([A-Z][A-Z0-9]*-\d+))?(?::(title|body))?$/;
const DAY = 86_400_000;
/** Edit drafts go stale sooner: the field they edit keeps moving. */
const ttl = (form: string) => (form.startsWith('edit:') ? 7 : 30) * DAY;

let scope = '';
let listening = false;
const queued = new Map<string, { data: Data; done?: (at: number) => void }>();
const timers = new Map<string, ReturnType<typeof setTimeout>>();

/** Drafts held in memory only, and why. */
export const unkept = new SvelteMap<string, 'too-big' | 'unavailable'>();

function storage(): Storage | null {
	if (blocked) return null; // the stand-in keeps nothing across a reload
	try {
		return window.localStorage;
	} catch {
		return null;
	}
}

function mark(form: string, why: 'too-big' | 'unavailable' | null) {
	if (why === null) {
		if (unkept.has(form)) unkept.delete(form);
	} else if (unkept.get(form) !== why) {
		unkept.set(form, why);
	}
}

function remove(key: string) {
	try {
		storage()?.removeItem(key);
	} catch {
		/* nothing stored, or nothing to do about it */
	}
}

function write(form: string) {
	const q = queued.get(form);
	clearTimeout(timers.get(form));
	timers.delete(form);
	queued.delete(form);
	if (!q || !scope) return;
	const at = Date.now();
	try {
		storage()!.setItem(scope + form, JSON.stringify({ ...q.data, at }));
		mark(form, null);
		q.done?.(at);
	} catch {
		// Private mode or quota: keep it in memory, and drop any older copy.
		remove(scope + form);
		mark(form, 'unavailable');
	}
}

/** Store a draft (debounced). Text over the cap, or no storage, keeps it in memory only. */
export function put(form: string, data: Data, done?: (at: number) => void) {
	let size = 0;
	for (const v of Object.values(data)) size += typeof v === 'string' ? v.length : Array.isArray(v) ? v.join('').length : 0;
	if (size > CAP || !storage()) {
		drop(form);
		mark(form, size > CAP ? 'too-big' : 'unavailable');
		return;
	}
	queued.set(form, { data, done });
	clearTimeout(timers.get(form));
	timers.set(form, setTimeout(() => write(form), DELAY));
}

/** Forget a draft: saved, discarded or emptied. */
export function drop(form: string) {
	clearTimeout(timers.get(form));
	timers.delete(form);
	queued.delete(form);
	mark(form, null);
	if (scope) remove(scope + form);
}

/** Write every pending draft now (the page is going away). */
export function flush() {
	for (const form of [...queued.keys()]) write(form);
}

/**
 * Start for this workspace and principal: drop expired drafts (anyone's) and
 * drafts of tickets that no longer exist (this principal's), and return the
 * rest of this principal's drafts by form.
 */
export function init(workspace: string, me: string, alive: (id: string) => boolean): Map<string, Stored> {
	scope = `${PREFIX}${encodeURIComponent(workspace)}:${encodeURIComponent(me)}:`;
	const out = new Map<string, Stored>();
	if (!listening) {
		listening = true;
		addEventListener('pagehide', flush);
		addEventListener('visibilitychange', () => document.visibilityState === 'hidden' && flush());
	}
	const ls = storage();
	if (!ls) return out;
	const now = Date.now();
	try {
		const keys: string[] = [];
		for (let i = 0; i < ls.length; i++) {
			const k = ls.key(i);
			if (k?.startsWith(PREFIX)) keys.push(k);
		}
		for (const k of keys) {
			// ws and principal are URI-encoded, so the form is what follows their two colons.
			const form = k.slice(PREFIX.length).split(':').slice(2).join(':');
			let rec: Stored | null = null;
			try {
				rec = JSON.parse(ls.getItem(k) ?? '');
			} catch {
				/* unreadable: dropped below */
			}
			if (!rec || typeof rec.at !== 'number' || now - rec.at > ttl(form)) {
				remove(k);
				continue;
			}
			if (!k.startsWith(scope)) continue;
			const m = FORM.exec(form);
			if (!m || (m[2] && !alive(m[2]))) remove(k);
			else out.set(form, rec);
		}
	} catch {
		/* storage went away mid-scan: start with what we have */
	}
	return out;
}

/** Remove every draft this principal stored here (signing out on a shared machine). */
export function clearPrincipal() {
	for (const t of timers.values()) clearTimeout(t);
	timers.clear();
	queued.clear();
	unkept.clear();
	const ls = storage();
	if (!ls || !scope) return;
	try {
		const doomed: string[] = [];
		for (let i = 0; i < ls.length; i++) {
			const k = ls.key(i);
			if (k?.startsWith(scope)) doomed.push(k);
		}
		for (const k of doomed) ls.removeItem(k);
	} catch {
		/* nothing more we can do */
	}
}

/** "14 Nov, 10:32": when a restored draft was last written. */
export const when = (at: number) => new Date(at).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
