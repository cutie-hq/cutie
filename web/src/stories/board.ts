// The board store on the in-browser simulator, shared by every story that
// reads it (dev-only, like the rest of this folder).
import { board } from '$lib/store.svelte';
import { MockBackend } from '$lib/backend/mock';

let booting: Promise<void> | undefined;

/**
 * Boot the board once per preview page. The simulator's seed needs a fresh
 * id registry (ticket numbers follow creation order), and all stories share
 * one page, so a story that interns an id must await this first. The seed
 * has no leases, so the simulator runs until an agent claims one, then
 * pauses so the cards hold still.
 */
export function bootBoard(): Promise<void> {
	booting ??= (async () => {
		if (board.backend) return; // already booted (this module reloaded by HMR)
		await board.init(new MockBackend(300));
		for (let i = 0; i < 50 && ![...board.tickets.values()].some((t) => t.lease); i++) await new Promise((r) => setTimeout(r, 100));
		board.mock?.setPaused(true);
	})();
	return booting;
}
