declare global {
	namespace App {
		interface PageState {
			/** This history entry was pushed by opening a ticket (closing pops it). */
			qtOpened?: boolean;
		}
	}
	/** The UI build's version: short git commit, or "dev" (vite.config.ts). */
	const __QT_VERSION__: string;
}
export {};
