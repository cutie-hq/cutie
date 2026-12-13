import { execFileSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import type { Page, WebSocketRoute } from '@playwright/test';
import { card, column, expect, fitsWidth, longPress, newTicket, panel, search, swipe, tag, test, tokens, viaProvider } from './fixtures';
import { localQtEnv, qt, seed, ssoAdminEmail, ssoEmail } from './global-setup';

/*
 * Board and live updates, plus the pinned read-only and reconnect failures.
 * Policy: AGENTS.md "Verifying changes". Each spec uses its own seeded ticket
 * (SMK-n is seed[n-1]) or creates its own, so specs run in parallel on the
 * shared server in any order.
 */

/** Drag card `id` onto column `to`; `held` runs over the column, before the drop. */
async function drag(page: Page, id: string, to: string, held?: () => Promise<void>) {
	const from = await card(page, id).boundingBox();
	const target = await column(page, to).boundingBox();
	if (!from || !target) throw new Error(`no box for ${id} or ${to}`);
	await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
	await page.mouse.down();
	await page.mouse.move(target.x + target.width / 2, target.y + target.height / 2, { steps: 8 });
	await held?.();
	await page.mouse.up();
}

test('sign in with a token and see the seeded board; switch it to the Classic theme', async ({ page }) => {
	// The page carries the build's CSP (the fixture fails the test on any violation).
	const csp = (await page.goto('/signin'))?.headers()['content-security-policy'] ?? '';
	expect(csp).toMatch(/script-src 'self' 'sha256-[^']+'/);
	expect(csp).toContain("frame-ancestors 'none'");
	await page.getByRole('button', { name: 'Use an API token instead' }).click();
	await page.getByLabel('API token').fill(tokens.admin);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await expect(page).toHaveURL(/\/board$/);
	await expect(card(page, 'SMK-1')).toContainText(seed[0].title);
	await expect(column(page, 'Todo')).toBeVisible();

	// The theme menu on the rail: Classic sticks across a reload.
	const html = page.locator('html');
	await expect(html).not.toHaveAttribute('data-theme', 'classic');
	await page.getByRole('button', { name: 'Theme', exact: true }).click();
	await page.getByRole('menuitemradio', { name: 'Classic', exact: true }).click();
	await expect(html).toHaveAttribute('data-theme', 'classic');
	await page.reload();
	await expect(html).toHaveAttribute('data-theme', 'classic');
});

/*
 * The identity provider (e2e/oidc-issuer.ts) is on another site, so this
 * also pins that the Strict session cookie reaches the board after the
 * cross-site redirect chain: the board loads signed in, with no reload.
 */
test('sign in through the identity provider, sign out; the uninvited are turned away', async ({ page }) => {
	const signInAs = async (email: string) => {
		await page.goto('/signin');
		await viaProvider(page, email);
	};
	await signInAs(ssoEmail);
	await expect(page).toHaveURL(/\/board$/);
	await expect(card(page, 'SMK-1')).toContainText(seed[0].title);

	await page.getByRole('button', { name: 'Sign out' }).click();
	await expect(page).toHaveURL(/\/signin/);
	expect((await page.request.get('/v1/me')).status()).toBe(401);

	await signInAs('nobody@example.test');
	await expect(page.getByRole('heading', { name: 'Not invited' })).toBeVisible();
	expect((await page.request.get('/v1/me')).status()).toBe(401);
});

/*
 * qt auth login's browser step: the CLI's link, opened signed out, goes
 * through the provider and comes back to the approval page with its code.
 * The CLI side is played through the API (cmd/qt tests drive the real CLI).
 */
test('approve a CLI sign-in after signing in through the identity provider', async ({ page, playwright, baseURL }) => {
	const cli = await playwright.request.newContext({ baseURL });
	const device = `${tag()}@laptop`;
	const start = await (await cli.post('/v1/auth/device', { data: { device } })).json();

	await page.goto(start.verification_uri_complete);
	await expect(page).toHaveURL(/\/signin\?next=/);
	await viaProvider(page, ssoEmail);

	await expect(page).toHaveURL(/\/device\?code=/);
	await expect(page.getByText(device)).toBeVisible();
	await expect(page.getByLabel('Code')).toHaveText(start.user_code);
	// A write user is offered read and write, never admin.
	await expect(page.getByRole('combobox', { name: 'Access' })).toHaveValue('write');
	await expect(page.getByRole('option', { name: 'admin' })).toHaveCount(0);
	await page.getByRole('button', { name: 'Approve' }).click();
	await expect(page.getByRole('heading', { name: 'Device signed in' })).toBeVisible();

	const res = await cli.post('/v1/auth/device/token', { data: { device_code: start.device_code } });
	expect(res.status()).toBe(200);
	const { token } = await res.json();
	const me = await (await cli.get('/v1/me', { headers: { Authorization: `Bearer ${token}` } })).json();
	expect(me).toMatchObject({ principal: 'e2e-sso', scope: 'write' });
	await cli.dispose();
});

test('phone: sign in with a token, then approve a CLI sign-in; no card, the actions at the bottom', async ({ phone, playwright, baseURL }) => {
	const page = await phone();
	await page.goto('/signin');
	await fitsWidth(page);
	await page.getByRole('button', { name: 'Use an API token instead' }).click();
	await page.getByLabel('API token').fill(tokens.read);
	const submit = page.getByRole('button', { name: 'Sign in', exact: true });
	expect((await submit.boundingBox())!.y).toBeGreaterThan(600);
	await submit.click();
	await expect(page).toHaveURL(/\/board$/);

	const cli = await playwright.request.newContext({ baseURL });
	const device = `${tag()}@phone`;
	const start = await (await cli.post('/v1/auth/device', { data: { device } })).json();
	const approver = await phone();
	await approver.goto(start.verification_uri_complete);
	await viaProvider(approver, ssoEmail);
	await expect(approver.getByLabel('Code')).toHaveText(start.user_code);
	await fitsWidth(approver);
	const deny = approver.getByRole('button', { name: 'Deny' });
	expect((await deny.boundingBox())!.y).toBeGreaterThan(600);
	await approver.getByRole('button', { name: 'Approve' }).click();
	await expect(approver.getByRole('heading', { name: 'Device signed in' })).toBeVisible();
	expect((await cli.post('/v1/auth/device/token', { data: { device_code: start.device_code } })).status()).toBe(200);
	await cli.dispose();
});

/*
 * A URL-only MCP client (a claude.ai connector): its authorization link,
 * opened signed out, goes through sign-in (the identity provider: only an
 * SSO sign-in approves, T-169) and back to the approve page; approving
 * returns the browser to the client with a code it trades for a token as
 * the approver. The client side is played through the API (Go tests drive a
 * real MCP client).
 */
test('connect a URL-only MCP client after signing in through the identity provider', async ({ page, playwright, baseURL }) => {
	const app = await playwright.request.newContext({ baseURL });
	const redirect = 'http://127.0.0.1:9/callback';
	const name = `App ${tag()}`;
	const reg = await (await app.post('/v1/oauth/register', { data: { client_name: name, redirect_uris: [redirect] } })).json();
	const verifier = randomBytes(32).toString('base64url');
	const q = new URLSearchParams({
		response_type: 'code',
		client_id: reg.client_id,
		redirect_uri: redirect,
		state: 'st',
		code_challenge: createHash('sha256').update(verifier).digest('base64url'),
		code_challenge_method: 'S256',
		resource: `${baseURL}/mcp`
	});
	let callback = '';
	await page.route('http://127.0.0.1:9/**', (route) => {
		callback = route.request().url();
		return route.fulfill({ body: 'back in the app' });
	});

	await page.goto(`/oauth/authorize?${q}`);
	await expect(page).toHaveURL(/\/signin\?next=/);
	await viaProvider(page, ssoAdminEmail);

	await expect(page).toHaveURL(/\/oauth\/authorize\?/);
	await expect(page.getByText(`${name} wants to use cutie as you`)).toBeVisible();
	await expect(page.getByLabel('Destination')).toHaveText('127.0.0.1');
	// An admin is offered admin, but write is the default.
	await expect(page.getByRole('combobox', { name: 'Access' })).toHaveValue('write');
	await page.getByRole('button', { name: 'Approve' }).click();
	await expect.poll(() => callback).toContain('code=');

	const back = new URL(callback).searchParams;
	expect(back.get('state')).toBe('st');
	expect(back.get('iss')).toBe(baseURL);
	const res = await app.post('/v1/oauth/token', {
		form: { grant_type: 'authorization_code', code: back.get('code')!, redirect_uri: redirect, client_id: reg.client_id, code_verifier: verifier }
	});
	expect(res.status()).toBe(200);
	const { access_token, scope } = await res.json();
	expect(scope).toBe('write');
	const me = await (await app.get('/v1/me', { headers: { Authorization: `Bearer ${access_token}` } })).json();
	expect(me).toMatchObject({ principal: 'e2e-sso-admin', scope: 'write' });
	await app.dispose();
});

test('drag a card to another status; it persists, priority unchanged', async ({ page, api, signIn }) => {
	await signIn(tokens.admin);
	await page.goto('/board');
	await expect(column(page, 'Todo').getByRole('button', { name: /^SMK-2 / })).toBeVisible();

	await drag(page, 'SMK-2', 'In progress');
	await expect
		.poll(async () => (await (await api.get('/v1/tickets/SMK-2')).json()).status)
		.toBe('in_progress');

	await page.reload();
	await expect(column(page, 'In progress').getByRole('button', { name: /^SMK-2 / })).toBeVisible();
	expect((await (await api.get('/v1/tickets/SMK-2')).json()).priority).toBe(seed[1].priority);
});

test('phone: swipe between statuses, long-press a card and Move to; status changes, priority stays, the status is remembered', async ({ api, phone }) => {
	const t = tag();
	const id = await newTicket(api, { title: `${t} on a phone`, priority: 2 });
	const page = await phone(tokens.admin);
	await page.goto('/board');
	await page.getByRole('button', { name: 'Filters' }).click();
	await page.getByRole('searchbox', { name: 'Search title, body or ID' }).fill(t);
	await page.getByRole('button', { name: /^Show 1 ticket$/ }).click();
	// A fresh browser opens on the first active status; swiping right goes back to Todo.
	await expect(page.getByRole('tab', { name: /^In progress/ })).toHaveAttribute('aria-selected', 'true');
	await swipe(page, page.getByRole('tabpanel'), 220);
	await expect(page.getByRole('tab', { name: /^Todo/ })).toHaveAttribute('aria-selected', 'true');
	await fitsWidth(page);

	await longPress(page, card(page, id));
	const move = page.getByRole('dialog', { name: `Move ${id}` });
	await move.getByRole('button', { name: 'In progress' }).click();
	await expect.poll(async () => (await (await api.get(`/v1/tickets/${id}`)).json()).status).toBe('in_progress');
	expect((await (await api.get(`/v1/tickets/${id}`)).json()).priority).toBe(2);

	await page.reload();
	await expect(page.getByRole('tab', { name: /^Todo/ })).toHaveAttribute('aria-selected', 'true');
});

test('create a ticket from the UI (its draft survives a reload); the API has it', async ({ page, api, signIn }) => {
	const title = `Created in the UI ${Date.now()}`;
	await signIn(tokens.admin);
	await page.goto('/board');
	await page.getByRole('button', { name: 'Create ticket' }).click();
	await page.getByRole('textbox', { name: 'Title' }).fill(title);

	// The unsent form is a draft kept in the browser: a reload brings it back.
	await page.reload();
	await page.getByRole('button', { name: 'Create ticket' }).click();
	await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(title);
	await expect(page.getByText(/^Draft from /)).toBeVisible();
	await page.getByRole('dialog').getByRole('button', { name: 'Create ticket' }).click();

	await expect(page.getByRole('button', { name: new RegExp(`^SMK-\\d+ ${title}$`) })).toBeVisible();
	await expect.poll(async () => (await api.get('/v1/tickets')).text()).toContain(title);
	// Creating it cleared the draft.
	await page.reload();
	await page.getByRole('button', { name: 'Create ticket' }).click();
	await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('');
});

test('a ticket created through the API appears without a reload', async ({ page, api, signIn }) => {
	const title = `Live from the API ${Date.now()}`;
	await signIn(tokens.admin);
	await page.goto('/board');
	await expect(card(page, 'SMK-1')).toBeVisible();

	const res = await api.post('/v1/tickets', { data: { title, status: 'todo' } });
	expect(res.ok()).toBe(true);
	await expect(column(page, 'Todo').getByRole('button', { name: new RegExp(` ${title}$`) })).toBeVisible();
});

test('a read-only token gets a view-only board', async ({ page, signIn }) => {
	await signIn(tokens.read);
	await page.goto('/board');
	await expect(card(page, 'SMK-3')).toBeVisible();
	await expect(page.getByText('View only')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Create ticket' })).toHaveCount(0);

	// Cards don't drag: a drag would clone the card into a ghost under the pointer.
	await drag(page, 'SMK-3', 'In progress', () => expect(card(page, 'SMK-3')).toHaveCount(1));

	// No admin controls: the panel can't delete, settings can't change anything.
	await card(page, 'SMK-3').click();
	await expect(panel(page, 'SMK-3')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Delete ticket' })).toHaveCount(0);
	await page.goto('/settings');
	await expect(page.getByText('Only an admin token can change statuses.')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Add status' })).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Create project' })).toHaveCount(0);
});

test('after the connection drops, the board catches up without a reload', async ({ page, context, api, signIn }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Before the drop ${t}` });
	// Chromium's offline mode leaves an open WebSocket up, so the stream is
	// routed: while `down`, the socket is closed and reconnects are refused.
	let down = false;
	const sockets: WebSocketRoute[] = [];
	await page.routeWebSocket(/\/v1\/ws/, (ws) => {
		if (down) return ws.close();
		ws.connectToServer();
		sockets.push(ws);
	});
	await signIn(tokens.admin);
	await page.goto('/board');
	await search(page, t);
	await expect(card(page, id)).toBeVisible();
	await expect(page.getByText('Live', { exact: true })).toBeVisible();
	// A page reload would drop this marker, and would also show the new title.
	await page.evaluate(() => ((window as { stayed?: boolean }).stayed = true));

	down = true;
	await context.setOffline(true);
	for (const ws of sockets) await ws.close();
	await expect(page.getByText('Reconnecting...')).toBeVisible();
	const res = await api.patch(`/v1/tickets/${id}`, { data: { title: `After the drop ${t}` } });
	expect(res.ok(), await res.text()).toBe(true);

	down = false;
	await context.setOffline(false);
	await expect(card(page, id)).toContainText(`After the drop ${t}`, { timeout: 10_000 });
	await expect(page.getByText('Live', { exact: true })).toBeVisible();
	expect(await page.evaluate(() => (window as { stayed?: boolean }).stayed)).toBe(true);
});

/*
 * A local board (qt init) through qt ui (T-199): the printed key URL opens
 * it with no sign-in, the hosted-only parts are gone, and a ticket made
 * with qt appears live.
 */
test('a local board through qt ui: the key URL opens it, no sign-in or tokens, qt changes appear live', async ({ page }) => {
	const url = process.env.CUTIE_E2E_LOCAL_URL!;
	await page.goto(url);
	await expect(page).toHaveURL(/\/board$/);
	await expect(column(page, 'Todo')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Sign out' })).toHaveCount(0);

	const title = `Made with qt ${tag()}`;
	execFileSync(qt, ['new', title], { cwd: process.env.CUTIE_E2E_LOCAL_DIR, env: localQtEnv() });
	await expect(column(page, 'Todo').getByRole('button', { name: new RegExp(` ${title}$`) })).toBeVisible();

	await page.getByRole('link', { name: 'Settings' }).click();
	await expect(page.getByRole('heading', { name: 'Statuses' })).toBeVisible();
	await expect(page.getByRole('heading', { name: 'Agent tokens' })).toHaveCount(0);
	await expect(page.getByRole('heading', { name: 'People' })).toHaveCount(0);
});
