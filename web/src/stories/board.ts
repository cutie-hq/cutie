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

/**
 * Give an agent identity an avatar and its holder a display name, as the
 * server's agent.added and /v1/people do, for stories that draw fixed leases
 * without booting the simulator. The store keeps avatars private (only
 * changes from the backend set them), so this writes the field directly.
 */
export function seedAgent(holder: string, agent: string | undefined, avatar: number | undefined, name?: string) {
	const store = board as unknown as { avatars: Map<string, number> };
	if (avatar !== undefined) store.avatars = new Map(store.avatars).set(holder + '\n' + (agent ?? ''), avatar);
	if (name) board.people = [...board.people.filter((p) => p.principal !== holder), { principal: holder, name }];
}

/**
 * Remember the board's avatars and people as they are now, and return the
 * function that puts them back: a story's `beforeEach` that calls seedAgent
 * returns it, so its seeds don't leak into later stories on the shared board
 * (an extra idle desk in the Agent View). seedAgent replaces both rather than
 * mutating them, so keeping the references is enough.
 */
export function keepAgents(): () => void {
	const store = board as unknown as { avatars: Map<string, number> };
	const avatars = store.avatars;
	const people = board.people;
	return () => {
		store.avatars = avatars;
		board.people = people;
	};
}
