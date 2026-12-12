// The Agent View's floor (T-187): every lease in view, grouped into one desk
// per agent identity (a lease's holder and its agent, T-190), with a well per
// status, plus the ready queue for the belt. Derived from the board store
// only: the columns (so the project in view and the filter bar apply),
// members and the agent identities the server has given avatars.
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
	/** Leases held in view; 0 for an idle desk. */
	held: number;
	/** Status id → the tickets this desk holds there, in claim order. */
	wells: Map<number, number[]>;
}

export interface Floor {
	busy: Desk[];
	idle: Desk[];
	/** The statuses holding any lease in view, in board order: every desk's wells. */
	statuses: Status[];
	/** The ready queue in claim order (all of it; the belt draws what fits). */
	belt: number[];
}

export const deskKey = (holder: string, agent?: string) => holder + '\n' + (agent ?? '');

const byName = (a: Desk, b: Desk) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }) || a.key.localeCompare(b.key);

/**
 * Build the floor. Call it inside a `$derived`: it tracks the columns
 * (rev, filters), statuses, members, people and avatars, but not each
 * ticket, the way `board.columns` reads them.
 */
export function buildFloor(): Floor {
	const columns = board.columns;
	const ordered = board.ordered;
	const members = board.members;
	const known = board.knownAgents;
	const ready = board.readyStatusId;
	void board.people; // display names
	return untrack(() => {
		const desks = new Map<string, Desk>();
		const leased = new Set<number>();
		for (const s of ordered) {
			for (const n of columns.get(s.id) ?? []) {
				const l = board.tickets.get(n)?.lease;
				if (!l) continue;
				const key = deskKey(l.holder, l.agent);
				let d = desks.get(key);
				if (!d) {
					d = { key, holder: l.holder, agent: l.agent, name: l.agent ?? board.nameOf(l.holder), held: 0, wells: new Map() };
					desks.set(key, d);
				}
				d.held++;
				const w = d.wells.get(s.id);
				if (w) w.push(n);
				else d.wells.set(s.id, [n]);
				leased.add(s.id);
			}
		}
		// Busy counts every lease, in view or not: an identity whose leases the
		// filters hide has no desk, never an idle one.
		const busy = new Set<string>();
		const busyPrincipals = new Set<string>();
		for (const t of board.tickets.values())
			if (t.lease) {
				busy.add(deskKey(t.lease.holder, t.lease.agent));
				busyPrincipals.add(t.lease.holder);
			}
		const idle = new Map<string, Desk>();
		const addIdle = (holder: string, agent?: string) => {
			const key = deskKey(holder, agent);
			if (busy.has(key) || idle.has(key) || (!agent && busyPrincipals.has(holder))) return;
			idle.set(key, { key, holder, agent, name: agent ?? board.nameOf(holder), held: 0, wells: new Map() });
		};
		for (const m of members) addIdle(m);
		for (const a of known) addIdle(a.holder, a.agent);
		const belt = (columns.get(ready) ?? []).filter((n) => {
			const t = board.tickets.get(n);
			return !!t && board.isReady(t);
		});
		return {
			busy: [...desks.values()].sort(byName),
			idle: [...idle.values()].sort(byName),
			statuses: ordered.filter((s) => leased.has(s.id)),
			belt
		};
	});
}

/** A lease about to run out: under a fifth of its window left (LeaseBar's rule). */
export function expiring(lease: { renewed_at: string; expires_at: string }, now: number): boolean {
	const exp = Date.parse(lease.expires_at);
	return exp - now < (exp - Date.parse(lease.renewed_at)) * 0.2;
}
