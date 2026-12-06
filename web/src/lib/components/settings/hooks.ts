import type { HookFilter, Hook } from '$lib/types';

/*
 * Webhook event groups (T-166): the type prefixes a hook's filter matches,
 * grouped as people think of them. A prefix matches its own events
 * (`lease` → lease.acquired, lease.renewed, ...). None picked sends every
 * event.
 */
export const EVENT_GROUPS = [
	{ key: 'tickets', label: 'Tickets', noun: 'ticket', types: ['ticket'] },
	{ key: 'comments', label: 'Comments', noun: 'comment', types: ['comment'] },
	{ key: 'leases', label: 'Leases', noun: 'lease', types: ['lease'] },
	{ key: 'attachments', label: 'Attachments', noun: 'attachment', types: ['attachment'] },
	{ key: 'setup', label: 'Board setup', noun: 'board setup', types: ['statuses', 'labels', 'settings', 'project'] },
	{ key: 'members', label: 'Members', noun: 'member', types: ['member'] }
] as const;

/** The groups a filter's types cover (a group counts when all its prefixes are there). */
export function groupsOf(f: HookFilter | undefined): Set<string> {
	const types = new Set(f?.types ?? []);
	return new Set(EVENT_GROUPS.filter((g) => g.types.every((t) => types.has(t))).map((g) => g.key));
}

/** What a hook sends, in words: "ticket and comment events in PLAT; leaves out triage-bot". */
export function describe(f: HookFilter | undefined): string {
	const groups = EVENT_GROUPS.filter((g) => groupsOf(f).has(g.key)).map((g) => g.noun);
	const other = (f?.types ?? []).filter((t) => !EVENT_GROUPS.some((g) => (g.types as readonly string[]).includes(t)));
	const what = [...groups, ...other];
	const list = what.length < 2 ? what.join('') : `${what.slice(0, -1).join(', ')} and ${what[what.length - 1]}`;
	let out = what.length ? `${list} events` : 'every event';
	if (f?.project) out += ` in ${f.project}`;
	if (f?.ids?.length) out += `, ${f.ids.length} ${f.ids.length === 1 ? 'ticket' : 'tickets'}`;
	if (f?.exclude_actors?.length) out += `; leaves out ${f.exclude_actors.join(', ')}`;
	return out;
}

/** The state as people say it, with its colour (a dot beside the word, so the text keeps its contrast). */
export const STATE = {
	enabled: { label: 'sending', dot: 'var(--cat-done)' },
	failing: { label: 'paused', dot: 'var(--destructive)' },
	disabled: { label: 'off', dot: 'var(--cat-cancelled)' }
} satisfies Record<Hook['state'], { label: string; dot: string }>;

/** The host a hook sends to (dest is the URL's origin). */
export const host = (h: Hook) => h.dest.replace(/^https?:\/\//, '');
