import { test as base, expect, type APIRequestContext, type Page } from '@playwright/test';

/** Set by global-setup.ts, which runs before the workers start. */
const env = (k: string) => {
	const v = process.env[k];
	if (!v) throw new Error(`${k} is unset: run the suite through playwright test (global setup)`);
	return v;
};

export const tokens = {
	get admin() {
		return env('CUTIE_E2E_ADMIN');
	},
	get read() {
		return env('CUTIE_E2E_READ');
	},
	/** Write, as e2e-bot: another principal than the admin. */
	get bot() {
		return env('CUTIE_E2E_BOT');
	},
	/** Admin of a second workspace with no projects (first-run onboarding). */
	get fresh() {
		return env('CUTIE_E2E_FRESH');
	}
};

/** Sign in through the fake identity provider as email (oidc-issuer.ts), from the sign-in page. */
export async function viaProvider(page: Page, email: string) {
	await page.getByRole('link', { name: 'Sign in with Test IdP' }).click();
	await page.getByLabel('Email').fill(email);
	await page.getByRole('button', { name: 'Continue' }).click();
}

/** A unique tag for a spec's ticket titles: typed into the board search, it scopes the board to them. */
export const tag = () => `z${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`;

/**
 * Create a ticket through the API and return its id. P3 by default, so it
 * sorts below other specs' cards and never pushes them out of a column's
 * rendered window (columns are virtualized).
 */
export async function newTicket(api: APIRequestContext, fields: Record<string, unknown>): Promise<string> {
	const res = await api.post('/v1/tickets', { data: { status: 'todo', priority: 3, ...fields } });
	expect(res.ok(), await res.text()).toBe(true);
	return (await res.json()).id as string;
}

/** A ticket as the API has it, every field. */
export async function ticketJson(api: APIRequestContext, id: string) {
	return (await api.get(`/v1/tickets/${id}?fields=all`)).json();
}

/** The open ticket's side panel. */
export const panel = (page: Page, id: string) => page.getByRole('complementary', { name: `${id} details` });

/** Scope the board (or list, graph) to tickets whose title contains `q`. */
export const search = (page: Page, q: string) => page.locator('#search').fill(q);

/** A card on the board: its accessible name is "<id> <title>". */
export const card = (page: Page, id: string) => page.getByRole('button', { name: new RegExp(`^${id} `) });

/** A board column, by its status label. */
export const column = (page: Page, label: string) => page.getByRole('region', { name: label, exact: true });

/** A phone (T-166): 375 px wide, touch. */
export const PHONE = { viewport: { width: 375, height: 812 }, isMobile: true, hasTouch: true };

/** The page fits the phone's width: nothing scrolls the page sideways. */
export async function fitsWidth(page: Page) {
	expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
}

/** Hold a finger (the mouse, on a touch page) on an element: a long-press. */
export async function longPress(page: Page, target: ReturnType<Page['locator']>) {
	const box = await target.boundingBox();
	if (!box) throw new Error('no box to press');
	await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
	await page.mouse.down();
	await page.waitForTimeout(650);
	await page.mouse.up();
}

/** A real touch swipe across the middle of `target` (Chromium's touch events, so the browser's touch-action applies). */
export async function swipe(page: Page, target: ReturnType<Page['locator']>, dx: number) {
	const box = await target.boundingBox();
	if (!box) throw new Error('no box to swipe');
	const cdp = await page.context().newCDPSession(page);
	const x0 = box.x + box.width / 2 - dx / 2;
	const y = box.y + Math.min(box.height / 2, 120);
	await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: x0, y }] });
	for (let i = 1; i <= 8; i++) await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: x0 + (dx * i) / 8, y }] });
	await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
	await cdp.detach();
}

/**
 * Record the page's Content-Security-Policy violations (T-214): the browser reports each
 * one as a console error. The page and phone fixtures fail a test that caused any.
 */
function cspViolations(page: Page): string[] {
	const seen: string[] = [];
	page.on('console', (m) => {
		if (m.type() === 'error' && /Content Security Policy/i.test(m.text())) seen.push(m.text());
	});
	return seen;
}

export const test = base.extend<{
	api: APIRequestContext;
	signIn: (token: string) => Promise<void>;
	/** A page in a phone-sized touch context, signed in with `token` if given. */
	phone: (token?: string) => Promise<Page>;
}>({
	baseURL: async ({}, use) => use(env('CUTIE_E2E_URL')),

	page: async ({ page }, use) => {
		const csp = cspViolations(page);
		await use(page);
		expect(csp, 'CSP violations').toEqual([]);
	},

	/** The API as the admin token (bearer, no cookie). */
	api: async ({ playwright }, use) => {
		const api = await playwright.request.newContext({
			baseURL: env('CUTIE_E2E_URL'),
			extraHTTPHeaders: { Authorization: `Bearer ${tokens.admin}` }
		});
		await use(api);
		await api.dispose();
	},

	/** Start a browser session (the cutie_session cookie) without the form. */
	signIn: async ({ page, baseURL }, use) => {
		await use(async (token) => {
			// The browser's Origin: qt serve refuses cross-site session requests.
			const res = await page.request.post('/v1/session', { data: { token }, headers: { Origin: baseURL! } });
			expect(res.ok()).toBe(true);
		});
	},

	phone: async ({ browser, baseURL }, use) => {
		const contexts: Awaited<ReturnType<typeof browser.newContext>>[] = [];
		const csp: string[][] = [];
		await use(async (token) => {
			const ctx = await browser.newContext({ ...PHONE, baseURL });
			contexts.push(ctx);
			if (token) {
				const res = await ctx.request.post('/v1/session', { data: { token }, headers: { Origin: baseURL! } });
				expect(res.ok()).toBe(true);
			}
			const page = await ctx.newPage();
			csp.push(cspViolations(page));
			return page;
		});
		for (const c of contexts) await c.close();
		expect(csp.flat(), 'CSP violations').toEqual([]);
	}
});

export { expect };
