import type { Change, Comment, LinkState, Snapshot, Status, Ticket, TicketPatch } from '$lib/types';

/**
 * The seam between the UI and a server. The mock implements it in memory;
 * phase 2 implements it over HTTP + a WebSocket to `qt serve`.
 */
export interface Backend {
	load(): Promise<Snapshot>;
	/** Stream committed changes after `since`. Returns an unsubscribe. */
	subscribe(
		since: number,
		onChanges: (c: Change[]) => void,
		onLink: (s: LinkState) => void
	): () => void;

	create(fields: TicketPatch & { title: string }): Promise<Ticket>;
	/** Compare-and-set update; rejects with ApiError('conflict') on a stale version. */
	update(n: number, ifVersion: number, patch: TicketPatch): Promise<Ticket>;
	release(n: number): Promise<Ticket>;
	comments(n: number): Promise<Comment[]>;
	addComment(n: number, body: string): Promise<Comment>;
	history(n: number): Promise<Change[]>;
	putStatuses(statuses: Status[]): Promise<Status[]>;
}
