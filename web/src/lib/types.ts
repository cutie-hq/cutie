// Domain types mirror internal/model's JSON so the real server can drop in
// behind the Backend seam without the UI noticing.

export type Category = 'todo' | 'active' | 'done' | 'cancelled';
export const CATEGORY_ORDER: Category[] = ['todo', 'active', 'done', 'cancelled'];

export interface Status {
	id: number;
	name: string;
	category: Category;
	position: number;
	satisfies_deps?: boolean;
}

export interface Label {
	id: number;
	name: string;
}

export interface Lease {
	holder: string;
	status_id: number;
	acquired_at: string;
	expires_at: string;
}

export interface Ticket {
	n: number;
	title: string;
	body?: string;
	status_id: number;
	assignee?: string;
	priority: number; // 0 = most urgent
	labels?: number[];
	parent?: number;
	depends_on?: number[];
	version: number;
	created_at: string;
	updated_at: string;
	lease?: Lease;
}

export interface Comment {
	id: number;
	author: string;
	body: string;
	created_at: string;
}

/** Event type names match model.Ev* in the Go server. */
export type EventType =
	| 'ticket.created'
	| 'ticket.updated'
	| 'lease.acquired'
	| 'lease.renewed'
	| 'lease.released'
	| 'lease.expired'
	| 'comment.added'
	| 'statuses.set'
	| 'labels.created'
	| 'settings.updated';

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
	statuses?: Status[];
	labels?: Label[];
	/** Human summary for the history timeline, e.g. "todo → in_review". */
	summary?: string;
}

export type Scope = 'read' | 'write' | 'admin';

export interface Snapshot {
	seq: number;
	me: string;
	scope: Scope;
	workspace: string;
	/** Default claim lease, ms; seeds the lease bar for leases already running. */
	leaseTtl: number;
	statuses: Status[];
	labels: Label[];
	tickets: Ticket[];
}

export interface TicketPatch {
	title?: string;
	body?: string;
	status_id?: number;
	priority?: number;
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
