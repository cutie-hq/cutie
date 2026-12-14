// UI-owned shapes. Wire types come from $lib/api/types (the generated
// OpenAPI schema); the ones the UI uses as-is are re-exported here.

import type { AgentAvatar, AgentsPassed, BoardRow, Category, Comment, EventType, Priority, Project, Scope, Status } from '$lib/api/types';

export type { AgentAvatar, Attachment, BoardLease as Lease, Link, Category, Comment, EventType, Priority, Project, Scope, Status } from '$lib/api/types';
export type {
	AuditEntry,
	AuditResponse,
	CIPolicy,
	CIPolicyInput,
	Hook,
	HookCreateInput,
	HookCreated,
	HookFilter,
	HookPatch,
	HookReset,
	Identity,
	IdentityRequest,
	Person,
	RemoveResult,
	SessionInfo,
	TokenCreated,
	TokenInfo,
	TokenRequest
} from '$lib/api/types';
export { fmtId, idMatcher, internId, linkedId, parseId, prefixOf } from '$lib/ids';

export const CATEGORY_ORDER: Category[] = ['todo', 'active', 'done', 'cancelled'];
export const PRIORITIES: Priority[] = [0, 1, 2, 3];

/** The UI's label: a name interned to a small stable id. */
export interface Label {
	id: number;
	name: string;
}

/**
 * A board row keyed by the UI's number for its id (see $lib/ids), with
 * labels interned to ids, its project's id, and the lazily fetched body.
 */
export type Ticket = Omit<BoardRow, 'labels' | 'id'> & {
	/** The project's id: the one whose prefix starts the ticket's id. */
	project: number;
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
	/** attachment.added / attachment.removed: attachment `id` on ticket `n`. */
	attachment?: { id: number; n: number };
	removedAttachment?: { id: number; n: number };
	statuses?: Status[];
	/** project.*: the workspace's projects after the change. */
	projects?: Project[];
	/** member.*: the workspace's current members' principals after the change. */
	members?: string[];
	/** agent.added: an agent identity got its avatar. */
	agent?: AgentAvatar;
	/** comment.added with outcome passed: this identity finished a stage on `comment.n`; its desk scores one while that ticket is in view (T-203). */
	passed?: { principal: string; agent?: string };
	/** settings.updated: the workspace's ready status changed. */
	readyStatusId?: number;
	labels?: Label[];
	/** Human summary for the history timeline, e.g. "todo → in_review". */
	summary?: string;
	/** The event created the ticket or changed its title or body (what full-text search sees). */
	text?: boolean;
}

/**
 * The Agent View's passed outcomes (T-203) as the backend hands them to the
 * store: each identity's [ticket n, comment id] pairs, with n the UI's
 * number for the ticket (the backend resolves the wire's server numbers
 * through its `ids`), and the seq they are current at.
 */
export type PassedOutcomes = Omit<AgentsPassed, 'ids'>;

export interface Snapshot {
	seq: number;
	me: string;
	scope: Scope;
	/** This sign-in may mint and rotate tokens and approve device and MCP sign-ins (T-169): the server decides. */
	canMint: boolean;
	/** A local board (qt ui, T-199): no sign-in, tokens, sessions or invites. */
	local: boolean;
	workspace: string;
	/** The server's build: short git commit, or "dev". */
	version: string;
	/** In id order; a new workspace has none until an admin creates one. */
	projects: Project[];
	statuses: Status[];
	labels: Label[];
	/** Current members' principals, sorted: who can be assigned. */
	members: string[];
	/** Every agent identity's avatar (agent.added keeps it live). */
	agents: AgentAvatar[];
	tickets: Ticket[];
	/** The workspace's ready status (by id, which survives a rename): where claim_next takes work from. */
	readyStatusId: number;
}

export interface TicketPatch {
	/** Create only: the project's id (a ticket never moves between projects). */
	project?: number;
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
		public hint?: string,
		/** The error's `extra` details, e.g. an OAuth request's `redirect`. */
		public extra?: Record<string, unknown>
	) {
		super(message);
	}
}

export const statusLabel = (s: Pick<Status, 'name'>) => {
	const t = s.name.replace(/_/g, ' ');
	return t.charAt(0).toUpperCase() + t.slice(1);
};
