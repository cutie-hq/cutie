declare global {
	namespace App {
		interface PageState {
			/** The open ticket, on a /tickets/AUTH-n entry (shallow, or the real route after a switch). */
			ticket?: number;
			/** How it shows; absent means the full view (a fresh load, or an entry from before T-232). */
			view?: 'panel' | 'full';
		}
	}
	/** The UI build's version: short git commit, or "dev" (vite.config.ts). */
	const __CUTIE_VERSION__: string;
}
export {};
