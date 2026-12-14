import type {
	Attachment,
	Change,
	CIPolicy,
	CIPolicyInput,
	Hook,
	HookCreateInput,
	HookCreated,
	HookPatch,
	HookReset,
	Link,
	Comment,
	Identity,
	IdentityRequest,
	LinkState,
	Person,
	Project,
	RemoveResult,
	SessionInfo,
	AuditResponse,
	Snapshot,
	Status,
	Ticket,
	TicketPatch,
	TokenCreated,
	TokenInfo,
	TokenRequest
} from '$lib/types';
import type { AgentsPassed } from '$lib/api/types';

/** Receives the live stream. */
export interface Subscriber {
	onChanges(changes: Change[]): void;
	onLink(state: LinkState): void;
	/** The server's history no longer matches ours: replace everything. */
	onReset(snapshot: Snapshot): void;
}

/**
 * The seam between the UI and a server. `HttpBackend` talks to `qt serve`
 * (REST + WebSocket); `MockBackend` simulates one in the browser.
 */
export interface Backend {
	load(): Promise<Snapshot>;
	/** Every agent identity's passed outcomes and the seq they are current at (T-203): the Agent View's scores, loaded when it opens, not with the snapshot. */
	passed(): Promise<AgentsPassed>;
	/** Stream committed changes after `since`. Returns an unsubscribe. */
	subscribe(since: number, sub: Subscriber): () => void;

	/** Ticket bodies are not in the snapshot; fetch one when it is opened. */
	body(n: number): Promise<string>;
	/**
	 * Full-text search over title, body and comments: every ticket with a word
	 * starting with each of the query's words (ANDed across the ticket). The
	 * server's index is stemmed: a prefix matches its stem's family, and one
	 * that runs past its stem ("searchi") matches the family of the words it
	 * starts ("searching", so also "search").
	 */
	search(text: string, signal?: AbortSignal): Promise<number[]>;
	create(fields: TicketPatch & { title: string }): Promise<Ticket>;
	/** Compare-and-set update; rejects with ApiError('version_conflict') on a stale version. */
	update(n: number, ifVersion: number, patch: TicketPatch): Promise<Ticket>;
	release(n: number): Promise<Ticket>;
	/** Permanent (admin only); rejects with ApiError on a stale version or a refusal. */
	deleteTicket(n: number, ifVersion: number): Promise<void>;
	comments(n: number): Promise<Comment[]>;
	addComment(n: number, body: string): Promise<Comment>;
	/** Permanent: your own comment, or any as admin. */
	deleteComment(n: number, id: number): Promise<void>;
	/**
	 * What the detail view shows beside the body, in one read: attachment
	 * metadata (the bytes download from attachmentURL) and links.
	 */
	extras(n: number): Promise<{ attachments: Attachment[]; links: Link[] }>;
	/** Upload one file; rejects with ApiError('too_large') over the per-file limit. */
	attach(n: number, file: File): Promise<void>;
	removeAttachment(n: number, id: number): Promise<void>;
	/** A URL that downloads the file (the session cookie authorises it). */
	attachmentURL(n: number, id: number): string;
	history(n: number): Promise<Change[]>;
	putStatuses(statuses: Status[]): Promise<Status[]>;
	/** Admin. Each resolves to the workspace's projects after the change. */
	createProject(prefix: string, name: string): Promise<Project[]>;
	/** The prefix can change only while the project has issued no ids. */
	updateProject(id: number, patch: { prefix?: string; name?: string }): Promise<Project[]>;
	/** Only a project that has issued no ids, and not the last one. */
	deleteProject(id: number): Promise<Project[]>;
	/** Your tokens; `all` (admin) lists every token in the workspace. */
	tokens(all: boolean): Promise<TokenInfo[]>;
	/** The raw token is in the result once, never again. */
	mintToken(req: TokenRequest): Promise<TokenCreated>;
	/** A service principal (no invite) left with no credential is removed, as removeMember(principal); never the caller. */
	revokeToken(id: string): Promise<void>;
	/** A new secret for the same principal, scope and owner, with a new id; the old token stops working. The raw token is in the result once. */
	rotateToken(id: string): Promise<TokenCreated>;
	/** Admin: the CI trust policies; each is a live credential for its principal. */
	ciPolicies(): Promise<CIPolicy[]>;
	/** Admin: trust a CI provider's jobs; the principal joins the workspace. */
	createCIPolicy(req: CIPolicyInput): Promise<CIPolicy>;
	/** Admin: its live CI tokens stop; a principal left with no credential is removed, as revokeToken. */
	deleteCIPolicy(id: string): Promise<void>;
	/** Admin: the workspace's webhooks. */
	hooks(): Promise<Hook[]>;
	/** The URL and signing secret are in the result once. */
	createHook(req: HookCreateInput): Promise<HookCreated>;
	/** enabled: true resumes a paused (failing) hook from its cursor. */
	patchHook(id: string, patch: HookPatch): Promise<Hook>;
	/** Skips everything not yet sent: the cursor moves to now. */
	resetHook(id: string): Promise<HookReset>;
	/** A new signing secret, returned once; the old one stops verifying at once. */
	rotateHookSecret(id: string): Promise<string>;
	deleteHook(id: string): Promise<void>;
	/** Admin: people invited to sign in through OIDC. */
	identities(): Promise<Identity[]>;
	invite(req: IdentityRequest): Promise<Identity>;
	/** Also ends their sessions and revokes the tokens they own; as removeMember for their principal. */
	removeIdentity(id: string, transferTo?: string): Promise<void>;
	/** The workspace's members, with display names where known; `all` adds former members. */
	people(all: boolean): Promise<Person[]>;
	/** Admin: ends a membership; unassigns their open tickets (or hands them to transferTo), releases their leases, revokes their tokens. */
	removeMember(principal: string, transferTo?: string): Promise<RemoveResult>;
	/** Admin: the workspace's browser sessions. */
	sessions(): Promise<SessionInfo[]>;
	revokeSession(id: string): Promise<void>;
	/** Admin: the audit log, newest first; `cursor` is the previous page's next_cursor. */
	audit(cursor?: number): Promise<AuditResponse>;
	signOut(): Promise<void>;
}
