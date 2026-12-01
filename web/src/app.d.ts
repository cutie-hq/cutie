declare global {
	namespace App {
		interface PageState {
			/** The ticket shown in the full view, on a shallow /tickets/AUTH-n entry. */
			ticket?: number;
		}
	}
	/** The UI build's version: short git commit, or "dev" (vite.config.ts). */
	const __CUTIE_VERSION__: string;
}
export {};
