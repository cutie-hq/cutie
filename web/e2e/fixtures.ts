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

export const test = base.extend<{ api: APIRequestContext; signIn: (token: string) => Promise<void> }>({
	baseURL: async ({}, use) => use(env('CUTIE_E2E_URL')),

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
	}
});

export { expect };
