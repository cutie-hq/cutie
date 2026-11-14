import { test as base, expect, type APIRequestContext, type Page } from '@playwright/test';

/** Set by global-setup.ts, which runs before the workers start. */
const env = (k: string) => {
	const v = process.env[k];
	if (!v) throw new Error(`${k} is unset: run the suite through playwright test (global setup)`);
	return v;
};

export const tokens = {
	get admin() {
		return env('QT_E2E_ADMIN');
	},
	get read() {
		return env('QT_E2E_READ');
	}
};

/** A card on the board: its accessible name is "<id> <title>". */
export const card = (page: Page, id: string) => page.getByRole('button', { name: new RegExp(`^${id} `) });

/** A board column, by its status label. */
export const column = (page: Page, label: string) => page.getByRole('region', { name: label, exact: true });

export const test = base.extend<{ api: APIRequestContext; signIn: (token: string) => Promise<void> }>({
	baseURL: async ({}, use) => use(env('QT_E2E_URL')),

	/** The API as the admin token (bearer, no cookie). */
	api: async ({ playwright }, use) => {
		const api = await playwright.request.newContext({
			baseURL: env('QT_E2E_URL'),
			extraHTTPHeaders: { Authorization: `Bearer ${tokens.admin}` }
		});
		await use(api);
		await api.dispose();
	},

	/** Start a browser session (the qt_session cookie) without the form. */
	signIn: async ({ page, baseURL }, use) => {
		await use(async (token) => {
			// The browser's Origin: qt serve refuses cross-site session requests.
			const res = await page.request.post('/v1/session', { data: { token }, headers: { Origin: baseURL! } });
			expect(res.ok()).toBe(true);
		});
	}
});

export { expect };
