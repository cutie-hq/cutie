/*
 * The live demo's settings (T-259), pure so node --test can load them: the
 * demo is the UI on MockBackend, built with VITE_CUTIE_DEMO=1 (`make demo`).
 * demo.ts applies them to the build's env.
 */

/** The simulator's board size outside the demo (`npm run dev:mock`). */
export const MOCK_TICKETS = 5000;
/**
 * The demo's board size: the simulator's full 5,000, measured smooth on a
 * throttled phone (docs/design.md §12, "Live demo"). Re-measure with
 * VITE_CUTIE_DEMO_TICKETS before changing it.
 */
export const DEMO_TICKETS = 5000;
/** The most tickets VITE_CUTIE_DEMO_TICKETS may ask for. */
export const MAX_TICKETS = 20000;

/** How many tickets the simulator seeds. `override` is VITE_CUTIE_DEMO_TICKETS, honoured only in the demo and only as an integer in 1..MAX_TICKETS. */
export function seedSize(demo: boolean, override?: string): number {
	if (!demo) return MOCK_TICKETS;
	const n = Number(override);
	return override && Number.isInteger(n) && n >= 1 && n <= MAX_TICKETS ? n : DEMO_TICKETS;
}

/** The sessionStorage key that remembers a dismissed banner, for this browser session only. */
export const BANNER_KEY = 'cutie-demo-banner';

type Store = Pick<Storage, 'getItem' | 'setItem'>;

/** This tab's sessionStorage, or null where there is none or the browser blocks site data (merely reading it then throws). */
export function sessionStore(): Store | null {
	try {
		return typeof sessionStorage === 'undefined' ? null : sessionStorage;
	} catch {
		return null;
	}
}

/** Whether the visitor hid the banner earlier this session. No storage (or storage that throws) shows it. */
export function bannerDismissed(storage: Store | null | undefined): boolean {
	try {
		return storage?.getItem(BANNER_KEY) === '1';
	} catch {
		return false;
	}
}

/** Remember the dismissal for the session; without storage it lasts until the page goes. */
export function dismissBanner(storage: Store | null | undefined): void {
	try {
		storage?.setItem(BANNER_KEY, '1');
	} catch {
		// private mode or storage full: the banner stays hidden for this page only
	}
}
