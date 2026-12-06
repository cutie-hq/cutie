import { board } from '$lib/store.svelte';
import { drafts } from '$lib/drafts.svelte';
import { clearPrincipal } from '$lib/stash';
import { fmtId } from '$lib/types';

/*
 * Signing out discards this principal's drafts, from this tab and from the
 * browser's storage (a shared machine must not keep them), so ask first
 * when there are any. A session that merely expires keeps them. The Rail
 * renders the confirmation; the phone's Settings → Account starts it too.
 */
class SignOut {
	/** What would be lost; non-empty while the confirmation is open. */
	unsaved = $state<string[]>([]);

	start() {
		const ids = new Set([...drafts.tickets(), ...drafts.commented()]);
		this.unsaved = [...[...ids].sort((a, b) => a - b).map(fmtId), ...(drafts.newTicket ? ['a new ticket'] : [])];
		if (!this.unsaved.length) this.discardAndSignOut();
	}

	async discardAndSignOut() {
		drafts.clear();
		clearPrincipal();
		await board.signOut();
	}
}
export const signOut = new SignOut();
