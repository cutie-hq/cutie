// UI-owned shapes. Wire types come from $lib/api/types (the generated
// OpenAPI schema); the ones the UI uses as-is are re-exported here.

import type { BoardRow, Category, Comment, EventType, Priority, Scope, Status } from '$lib/api/types';

export type { BoardLease as Lease, Category, Comment, EventType, Priority, Scope, Status } from '$lib/api/types';

export const CATEGORY_ORDER: Category[] = ['todo', 'active', 'done', 'cancelled'];
export const PRIORITIES: Priority[] = [0, 1, 2, 3];

/** The UI's label: a name interned to a small stable id. */
export interface Label {
	id: number;
	name: string;
}

/** A board row with labels interned to ids, plus the lazily fetched body. */
export type Ticket = Omit<BoardRow, 'labels' | 'id'> & {
	labels?: number[];
	body?: string;
};

/**
 * A change is one committed event, normalised for the browser: it carries
 * the full post-image of whatever it touched so applying it is a single set.
 */
export interface Change {
	seq: number;
	ts: string;
	actor: string;
	type: EventType;
	ticket?: Ticket;
	comment?: Comment & { n: number };
	/** ticket.deleted: the ticket is gone from the board. */
	deleted?: number;
	/** comment.deleted: comment `id` on ticket `n` is gone. */
	deletedComment?: { id: number; n: number };
	statuses?: Status[];
	/** settings.updated: the workspace's ready status changed. */
	readyStatusId?: number;
	labels?: Label[];
	/** Human summary for the history timeline, e.g. "todo → in_review". */
	summary?: string;
	/** The event created the ticket or changed its title or body (what full-text search sees). */
	text?: boolean;
}

export interface Snapshot {
	seq: number;
	me: string;
	scope: Scope;
	workspace: string;
	/** The server's build: short git commit, or "dev". */
	version: string;
	statuses: Status[];
	labels: Label[];
	tickets: Ticket[];
	/** The workspace's ready status (by id, which survives a rename): where claim_next takes work from. */
	readyStatusId: number;
}

export interface TicketPatch {
	title?: string;
	body?: string;
	status_id?: number;
	priority?: Priority;
	assignee?: string;
	labels?: string[]; // names; unknown names are created
	depends_on?: number[];
	parent?: number;
}

export type LinkState = 'connecting' | 'live' | 'reconnecting' | 'signed-out';

export class ApiError extends Error {
	constructor(
		public code: string,
		message: string,
		public hint?: string
	) {
		super(message);
	}
}

export const fmtId = (n: number) => `T-${n}`;
/** "T-12" → 12; anything else (including "T-0", "no parent") → undefined. */
export const parseId = (id: string | undefined | null) => {
	const n = id ? Number(/^T-(\d+)$/.exec(id)?.[1]) : NaN;
	return n > 0 ? n : undefined;
};
export const statusLabel = (s: Pick<Status, 'name'>) => {
	const t = s.name.replace(/_/g, ' ');
	return t.charAt(0).toUpperCase() + t.slice(1);
};
