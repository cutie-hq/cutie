// The Agent View's floor (T-187): one fixed desk per agent identity (a
// lease's holder and its agent, T-190) that has ever leased, every lease in
// view in its desk's wells, and the ready queue for the belt. Derived from the
// board store only: the columns (so the project in view and the filter bar
// apply), members and the agent identities the server has given avatars.
// A desk's score (T-203) counts its identity's passed outcomes on the
// tickets in those columns: all-time with no filter, a sprint's when the
// view is filtered to its label.
//
// The layout holds still (comment 1093): desks are one A-to-Z list that only
// grows when a new identity first leases, and a desk with nothing greys out
// in place. Every desk has the same wells: the ready status and every active
// one, plus any other status only while a lease in view sits there. Members
// who have never leased (no avatar) are chips, not desks.
import { untrack } from 'svelte';
import { board } from '$lib/store.svelte';
import type { Status } from '$lib/types';

export interface Desk {
	/** The identity key: holder, a newline, then the agent (empty when the holder is the agent). */
	key: string;
	holder: string;
	agent?: string;
	/** As people read it: the agent's name, else the holder's display name. */
	name: string;
	/** Its score (T-203): the stages it reported passed (passed outcome comments) on the tickets in view; undefined until the passed outcomes load. */
	score?: number;
	/** Leases held in view. */
	held: number;
	/** Leases held anywhere, in view or not: 0 is an idle desk. */
	holds: number;
	/** Status id → the tickets this desk holds there, in claim order. */
	wells: Map<number, number[]>;
}

export interface Floor {
	/** Every identity that has ever leased (or holds a lease now), A to Z, busy or idle. */
	desks: Desk[];
	/** Members who have never leased: no avatar, no desk. A to Z. */
	chips: Desk[];
	/** Every desk's wells, in board order: the ready status, every active one, and any other holding a lease in view. */
	statuses: Status[];
	/** The ready queue in claim order (all of it; the belt draws what fits). */
	belt: number[];
}

export const deskKey = (holder: string, agent?: string) => holder + '\n' + (agent ?? '');

const byName = (a: Desk, b: Desk) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }) || a.key.localeCompare(b.key);

/**
 * Build the floor. Call it inside a `$derived`: it tracks the columns
 * (rev, filters), statuses, members, people, avatars and passed outcomes, but not each
 * ticket, the way `board.columns` reads them.
 */
export function buildFloor(): Floor {
	const columns = board.columns;
	const ordered = board.ordered;
	const members = board.members;
	const known = board.knownAgents;
	void board.passedRev;
	const loaded = board.passedLoaded;
	const ready = board.readyStatusId;
	void board.people; // display names
	return untrack(() => {
		const desks = new Map<string, Desk>();
		const deskOf = (holder: string, agent?: string) => {
			const key = deskKey(holder, agent);
			let d = desks.get(key);
			if (!d) {
				d = { key, holder, agent, name: agent ?? board.nameOf(holder), score: loaded ? 0 : undefined, held: 0, holds: 0, wells: new Map() };
				desks.set(key, d);
			}
			return d;
		};
		for (const a of known) deskOf(a.holder, a.agent);
		// Every lease counts towards its desk being busy, in view or not, so a
		// desk whose leases the filters all hide never reads as idle. A lease
		// whose identity has no avatar yet still gets its desk.
		const holders = new Set<string>();
		for (const t of board.tickets.values())
			if (t.lease) {
				deskOf(t.lease.holder, t.lease.agent).holds++;
				holders.add(t.lease.holder);
			}
		const leased = new Set<number>();
		/** agentKey → passed outcomes on the tickets in view. */
		const scores = new Map<string, number>();
		for (const s of ordered) {
			for (const n of columns.get(s.id) ?? []) {
				const p = loaded ? board.passed.get(n) : undefined;
				if (p) for (const k of p.values()) scores.set(k, (scores.get(k) ?? 0) + 1);
				const l = board.tickets.get(n)?.lease;
				if (!l) continue;
				const d = deskOf(l.holder, l.agent);
				d.held++;
				const w = d.wells.get(s.id);
				if (w) w.push(n);
				else d.wells.set(s.id, [n]);
				leased.add(s.id);
			}
		}
		// Only an identity with a desk (an avatar or a lease) shows its score.
		for (const [k, v] of scores) {
			const d = desks.get(k);
			if (d) d.score = v;
		}
		for (const d of desks.values()) holders.add(d.holder);
		const chips: Desk[] = [];
		for (const m of members)
			if (!holders.has(m)) chips.push({ key: deskKey(m), holder: m, name: board.nameOf(m), held: 0, holds: 0, wells: new Map() });
		const belt = (columns.get(ready) ?? []).filter((n) => {
			const t = board.tickets.get(n);
			return !!t && board.isReady(t);
		});
		return {
			desks: [...desks.values()].sort(byName),
			chips: chips.sort(byName),
			statuses: ordered.filter((s) => s.id === ready || s.category === 'active' || leased.has(s.id)),
			belt
		};
	});
}

/** A lease about to run out: under a fifth of its window left (LeaseBar's rule). */
export function expiring(lease: { renewed_at: string; expires_at: string }, now: number): boolean {
	const exp = Date.parse(lease.expires_at);
	return exp - now < (exp - Date.parse(lease.renewed_at)) * 0.2;
}
