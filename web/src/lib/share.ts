/*
 * A view's filters as a URL query string (T-233), the share link's format:
 *
 *   /board?project=T&q=lease&labels=area:api,kind:bug&assignee=anna&reporter=brendan&priority=1&epic=T-12&hide_epics=1&sort=id
 *
 * Names, never the UI's numbers: labels by name, the epic by its ticket id,
 * people by principal, the project by prefix. Anything at its default is left
 * out. A query string with any of these keys is a shared view (the store's
 * shared-filters mode); `shared=1` marks one whose filters are all clear, so
 * clearing them in that mode doesn't turn the URL into the viewer's own board.
 *
 * Pure, with no $lib imports: the Playwright suite imports it directly.
 */

export type ShareSort = 'updated' | 'id';

/** A shared view's filters. Absent means the default (every project, no filter, priority sort). */
export type Shared = {
	/** The project's prefix. */
	project?: string;
	q?: string;
	labels?: string[];
	/** A principal, or '' for unassigned (`assignee=-` in the URL, as the API spells it). */
	assignee?: string;
	reporter?: string;
	priority?: number;
	/** The epic's ticket id, e.g. T-12. */
	epic?: string;
	hideEpics?: true;
	sort?: ShareSort;
};

/** The query keys of a shared view; any one of them makes a URL shared. */
export const SHARE_KEYS = ['project', 'q', 'labels', 'assignee', 'reporter', 'priority', 'epic', 'hide_epics', 'sort', 'shared'] as const;

// Readable links: `:` `,` `/` are safe in a query value, so they stay as they are.
// `'` is escaped: the browser's location.search keeps it as %27, and the layout
// compares the two, so toQuery must give the browser's own form (else it rewrites forever).
const enc = (v: string) =>
	encodeURIComponent(v).replace(/%3A/gi, ':').replace(/%2C/gi, ',').replace(/%2F/gi, '/').replace(/'/g, '%27');

/**
 * The query string for `s`: '' when nothing is set, unless `marked` (the
 * shared-filters mode), which keeps `?shared=1` so the URL stays shared.
 */
export function toQuery(s: Shared, marked = false): string {
	const parts: string[] = [];
	const add = (k: string, v: string) => parts.push(`${k}=${enc(v)}`);
	if (s.project) add('project', s.project);
	if (s.q?.trim()) add('q', s.q.trim());
	if (s.labels?.length) add('labels', s.labels.join(','));
	if (s.assignee !== undefined) add('assignee', s.assignee === '' ? '-' : s.assignee);
	if (s.reporter) add('reporter', s.reporter);
	if (s.priority !== undefined) add('priority', String(s.priority));
	if (s.epic) add('epic', s.epic);
	if (s.hideEpics) add('hide_epics', '1');
	if (s.sort) add('sort', s.sort);
	if (!parts.length) return marked ? '?shared=1' : '';
	return '?' + parts.join('&');
}

/**
 * A query string's shared view: null when it has none of SHARE_KEYS (a bare
 * URL, or only unrelated params). `bad` names the values that can't be
 * filters (a priority outside 0–3, an unknown sort), for the caller's toast.
 */
export function fromQuery(search: string): { shared: Shared; bad: string[] } | null {
	const p = new URLSearchParams(search);
	if (!SHARE_KEYS.some((k) => p.has(k))) return null;
	const s: Shared = {};
	const bad: string[] = [];
	const get = (k: string) => p.get(k)?.trim() ?? '';
	if (get('project')) s.project = get('project');
	if (get('q')) s.q = get('q');
	const labels = get('labels').split(',').map((l) => l.trim()).filter(Boolean);
	if (labels.length) s.labels = [...new Set(labels)];
	if (p.has('assignee')) {
		const a = get('assignee');
		if (a) s.assignee = a === '-' ? '' : a;
	}
	if (get('reporter')) s.reporter = get('reporter');
	const prio = get('priority');
	if (prio) {
		if (/^[0-3]$/.test(prio)) s.priority = Number(prio);
		else bad.push(`priority ${prio}`);
	}
	if (get('epic')) s.epic = get('epic');
	const hide = get('hide_epics');
	if (hide === '1' || hide === 'true') s.hideEpics = true;
	const sort = get('sort');
	if (sort === 'updated' || sort === 'id') s.sort = sort;
	else if (sort && sort !== 'priority') bad.push(`sort ${sort}`);
	return { shared: s, bad };
}
