import { createHash } from 'node:crypto';
import type { Page } from '@playwright/test';
import { column, expect, fitsWidth, tag, test, tokens, viaProvider } from './fixtures';
import { ssoAdminEmail } from './global-setup';

/*
 * Admin and onboarding: statuses in Settings, agent tokens, people and
 * sessions, and a fresh workspace's first project. Policy: AGENTS.md "Verifying changes". The status spec adds a
 * board column on the shared server; no other spec depends on the set of
 * columns, only on its own tickets and the stock ones.
 */

/** The settings row of status `name`. */
const statusRow = (page: Page, name: string) =>
	page.getByRole('row').filter({ has: page.getByRole('button', { name: `Delete ${name}`, exact: true }) });

async function saveStatuses(page: Page) {
	await page.getByRole('button', { name: 'Save statuses' }).click();
	await expect(page.getByText('Statuses saved').last()).toBeVisible();
}

test('an admin adds, renames and removes a status; the board follows', async ({ page, api, signIn }) => {
	await signIn(tokens.admin);
	const statuses = async () => (await api.get('/v1/statuses')).text();

	await page.goto('/settings');
	await page.getByRole('button', { name: 'Add status' }).click();
	await statusRow(page, 'new_status').getByRole('textbox', { name: 'Status name' }).fill('smoke_stage');
	await saveStatuses(page);
	await expect.poll(statuses).toContain('"smoke_stage"');
	await page.goto('/board');
	await expect(column(page, 'Smoke stage')).toBeVisible();

	await page.goto('/settings');
	await statusRow(page, 'smoke_stage').getByRole('textbox', { name: 'Status name' }).fill('smoke_renamed');
	await saveStatuses(page);
	await expect.poll(statuses).toContain('"smoke_renamed"');
	await page.goto('/board');
	await expect(column(page, 'Smoke renamed')).toBeVisible();
	await expect(column(page, 'Smoke stage')).toHaveCount(0);

	await page.goto('/settings');
	await page.getByRole('button', { name: 'Delete smoke_renamed', exact: true }).click();
	await saveStatuses(page);
	await expect.poll(statuses).not.toContain('smoke_renamed');
	await page.goto('/board');
	await expect(column(page, 'Todo')).toBeVisible();
	await expect(column(page, 'Smoke renamed')).toHaveCount(0);
});

test('first run: a workspace with no projects creates one and lands on the board', async ({ page, signIn }) => {
	await signIn(tokens.fresh);
	await page.goto('/board');
	await expect(page.getByRole('heading', { name: 'Create your first project' })).toBeVisible();

	await page.getByRole('textbox', { name: 'Prefix' }).fill('FRS');
	await page.getByRole('textbox', { name: 'Name' }).fill('First run');
	await page.getByRole('button', { name: 'Create project' }).click();

	await expect(column(page, 'Todo')).toBeVisible();
	await expect.poll(async () => (await page.request.get('/v1/projects')).text()).toContain('"FRS"');
});

test('mint a token, rotate it and revoke it; invite a person; remove a member; end another browser\'s session; read the audit log', async ({ page, signIn, playwright, baseURL }) => {
	await signIn(tokens.admin);
	await page.goto('/settings');
	const me = (tok: string) => page.request.get('/v1/me', { headers: { Authorization: `Bearer ${tok}` } });

	// Signed in with a token, Agent tokens says how to get a token instead (T-169).
	const tokens_ = page.locator('#tokens');
	await expect(tokens_.getByRole('note')).toContainText('To create a token, run this on the server');
	await expect(tokens_.getByRole('button', { name: 'Mint token' })).toHaveCount(0);

	// Agent tokens through an SSO sign-in: shown once, works, rotated (the old one dies), revoked.
	await page.goto('/signin');
	await viaProvider(page, ssoAdminEmail);
	await expect(page).toHaveURL(/\/board$/);
	await page.goto('/settings');
	await expect(tokens_.getByRole('note')).toHaveCount(0);
	const name = tag();
	await tokens_.getByLabel("New token's name").fill(name);
	await tokens_.getByRole('button', { name: 'Mint token' }).click();
	const first = await page.getByLabel('New token', { exact: true }).inputValue();
	expect(first).toMatch(/^cutie_/);
	expect((await me(first)).status()).toBe(200);
	await tokens_.getByRole('button', { name: 'Done', exact: true }).click();
	await expect(page.getByLabel('New token', { exact: true })).toHaveCount(0);
	await tokens_.getByRole('button', { name: `Rotate ${name}` }).click();
	await page.getByRole('button', { name: 'Rotate token' }).click();
	const minted = await page.getByLabel('New token', { exact: true }).inputValue();
	expect(minted).toMatch(/^cutie_/);
	expect(minted).not.toBe(first);
	expect((await me(first)).status()).toBe(401);
	expect((await me(minted)).status()).toBe(200);
	await tokens_.getByRole('button', { name: 'Done', exact: true }).click();
	await tokens_.getByRole('button', { name: `Revoke ${name}` }).click();
	await page.getByRole('button', { name: 'Revoke token' }).click();
	await expect(tokens_.getByRole('button', { name: `Revoke ${name}` })).toHaveCount(0);
	expect((await me(minted)).status()).toBe(401);

	// People: invite by email; the principal follows the email.
	const email = `${name}@example.test`;
	const people = page.locator('#people');
	await people.getByLabel('Email to invite').fill(email);
	await expect(people.getByLabel("Invitee's principal")).toHaveValue(name);
	await people.getByRole('button', { name: 'Invite' }).click();
	await expect(people.getByRole('row').filter({ hasText: email })).toContainText('Invited');

	// A member without an invite (a service principal) is listed under People and removed there,
	// its open ticket reassigned.
	const svc = `svc-${name}`;
	const bearer = { Authorization: `Bearer ${tokens.admin}` };
	expect((await page.request.post('/v1/members', { data: { principal: svc }, headers: bearer })).ok()).toBe(true);
	const svcTicket = (await (await page.request.post('/v1/tickets', { data: { title: `${svc}'s`, assignee: svc }, headers: bearer })).json()).id as string;
	await page.reload();
	await people.getByRole('button', { name: `Remove ${svc}` }).click();
	await page.getByRole('dialog').getByLabel('Reassign open tickets to').selectOption('e2e-admin');
	await page.getByRole('dialog').getByRole('button', { name: 'Remove', exact: true }).click();
	await expect(people.getByRole('button', { name: `Remove ${svc}` })).toHaveCount(0);
	expect((await (await page.request.get(`/v1/tickets/${svcTicket}`, { headers: bearer })).json()).assignee).toBe('e2e-admin');

	// Revoking a service principal's last token removes it, and the dialog says so first.
	const bot = `bot-${name}`;
	// Minted by this SSO sign-in (the cookie; a bearer can't mint).
	expect((await page.request.post('/v1/tokens', { data: { principal: bot, scope: 'write', name: bot }, headers: { Origin: baseURL! } })).ok()).toBe(true);
	await page.reload();
	await tokens_.getByRole('button', { name: `Revoke ${bot}` }).click();
	await expect(page.getByRole('dialog')).toContainText(`This is ${bot}’s last credential: ${bot} will be removed`);
	await page.getByRole('button', { name: 'Revoke token' }).click();
	await expect(tokens_.getByRole('button', { name: `Revoke ${bot}` })).toHaveCount(0);
	expect(await (await page.request.get('/v1/people', { headers: bearer })).text()).not.toContain(`"${bot}"`);

	// Sessions: another browser signs in; ending its session signs it out.
	const other = await playwright.request.newContext({ baseURL });
	const res = await other.post('/v1/session', { data: { token: tokens.read }, headers: { Origin: baseURL! } });
	expect(res.ok()).toBe(true);
	const sess = (await other.storageState()).cookies.find((c) => c.name === 'cutie_session')!.value;
	const id = createHash('sha256').update(sess).digest('hex').slice(0, 12);
	await page.reload();
	await page.getByRole('button', { name: `End session of e2e-reader (${id})` }).click();
	await expect(page.getByRole('button', { name: `End session of e2e-reader (${id})` })).toHaveCount(0);
	expect((await other.get('/v1/me')).status()).toBe(401);
	await other.dispose();

	// Audit log: the session's end is recorded, by its listed id.
	await page.reload();
	await expect(page.locator('#audit').getByRole('row').filter({ hasText: id }).filter({ hasText: 'session.revoked' })).toHaveCount(1);
});

test('webhooks: add one (its secret shown once), make a new secret, delete it; CI jobs: trust a rule, remove it', async ({ page, signIn, api }) => {
	await signIn(tokens.admin);
	await page.goto('/settings');
	const name = tag();
	const reveal = page.getByRole('dialog', { name: 'Signing secret' });
	const dismiss = async () => {
		await expect(reveal.getByLabel('The secret')).toHaveText(/\S{16,}/);
		await reveal.getByRole('button', { name: 'Done' }).click();
		await reveal.getByRole('button', { name: 'Close without copying' }).click();
		await expect(reveal).toHaveCount(0);
	};

	const hooks = page.locator('#hooks');
	await hooks.getByRole('button', { name: 'Add webhook' }).click();
	const add = page.getByRole('dialog', { name: 'Add a webhook' });
	await add.getByLabel('Send events to').fill(`http://127.0.0.1:9/${name}`);
	await add.getByRole('button', { name: 'Tickets', exact: true }).click();
	await add.getByRole('button', { name: 'Add webhook' }).click();
	await dismiss();
	const row = hooks.getByRole('button', { name: /^Webhook 127\.0\.0\.1:9,/ });
	await expect(row).toBeVisible();
	const listed = async () => ((await (await api.get('/v1/hooks')).json()).hooks as { dest: string; filter?: { types?: string[] } }[]).filter((h) => h.dest === 'http://127.0.0.1:9');
	expect((await listed())[0].filter?.types).toEqual(['ticket']);

	await row.click();
	await page.getByRole('button', { name: 'New secret' }).click();
	await page.getByRole('button', { name: 'Make a new secret' }).click();
	await dismiss();
	await row.click();
	await page.getByRole('button', { name: 'Delete', exact: true }).click();
	await page.getByRole('button', { name: 'Delete webhook' }).click();
	await expect(row).toHaveCount(0);
	expect(await listed()).toHaveLength(0);

	const ci = page.locator('#ci');
	const bot = `ci-${name}`;
	await ci.getByRole('button', { name: 'Add rule' }).click();
	const trust = page.getByRole('dialog', { name: 'Trust CI jobs' });
	await trust.getByLabel('Which jobs').fill(`project_path:e2e/${name}:ref_type:branch:ref:main`);
	await trust.getByLabel('Acts as').fill(bot);
	await trust.getByRole('button', { name: 'Trust these jobs' }).click();
	const rule = ci.getByRole('button', { name: `CI rule for ${bot}` });
	await rule.click();
	// Its only credential: removing the rule removes the member too (T-162), and the sheet says so first.
	await expect(page.getByRole('dialog', { name: `CI rule for ${bot}` })).toContainText(`This is ${bot}’s last credential`);
	await page.getByRole('button', { name: 'Remove rule' }).click();
	await expect(rule).toHaveCount(0);
	expect(await (await api.get('/v1/people')).text()).not.toContain(`"${bot}"`);
});

test('phone: Settings index, then Agent tokens: mint in a sheet (Done before Copy asks), rotate, revoke', async ({ phone }) => {
	const page = await phone();
	const me = (tok: string) => page.request.get('/v1/me', { headers: { Authorization: `Bearer ${tok}` } });
	await page.goto('/signin');
	await viaProvider(page, ssoAdminEmail);
	await expect(page).toHaveURL(/\/board$/);
	await page.getByRole('navigation', { name: 'Views' }).getByRole('link', { name: 'Settings' }).click();
	await page.getByRole('link', { name: /^Agent tokens/ }).click();
	await expect(page).toHaveURL(/#tokens$/);
	await fitsWidth(page);

	const name = tag();
	await page.getByRole('button', { name: 'New token' }).click();
	const mint = page.getByRole('dialog', { name: 'New token' });
	await mint.getByLabel('Name', { exact: true }).fill(name);
	await mint.getByRole('button', { name: 'Mint token' }).click();
	const reveal = page.getByRole('dialog', { name: 'Your new token' });
	const first = (await reveal.getByLabel('The secret').textContent())!.trim();
	expect(first).toMatch(/^cutie_/);
	expect((await me(first)).status()).toBe(200);
	// Shown once: Escape doesn't close it, and Done before Copy asks first.
	await page.keyboard.press('Escape');
	await reveal.getByRole('button', { name: 'Done' }).click();
	await expect(reveal.getByRole('alert')).toContainText('You haven’t copied it.');
	await reveal.getByRole('button', { name: 'Close without copying' }).click();
	await expect(reveal).toHaveCount(0);

	const row = page.getByRole('button', { name: new RegExp(`^Token ${name},`) });
	await row.click();
	await page.getByRole('button', { name: /^Rotate A new secret/ }).click();
	await page.getByRole('button', { name: 'Rotate token' }).click();
	const rotated = page.getByRole('dialog', { name: `New secret for ${name}` });
	const second = (await rotated.getByLabel('The secret').textContent())!.trim();
	expect(second).not.toBe(first);
	expect((await me(first)).status()).toBe(401);
	await rotated.getByRole('button', { name: 'Done' }).click();
	await rotated.getByRole('button', { name: 'Close without copying' }).click();

	await row.click();
	await page.getByRole('button', { name: /^Revoke Ends it now/ }).click();
	await page.getByRole('button', { name: 'Revoke token' }).click();
	await expect(row).toHaveCount(0);
	expect((await me(second)).status()).toBe(401);
});

test('phone: Webhooks: add one in a sheet (secret shown once) and delete it; CI jobs: trust a rule and remove it', async ({ phone, api }) => {
	const page = await phone(tokens.admin);
	const name = tag();
	await page.goto('/settings');
	await page.getByRole('link', { name: 'Webhooks' }).click();
	await fitsWidth(page);
	await page.getByRole('button', { name: 'Add', exact: true }).click();
	const add = page.getByRole('dialog', { name: 'Add a webhook' });
	await add.getByLabel('Send events to').fill(`http://127.0.0.2:9/${name}`);
	await add.getByRole('button', { name: 'Comments', exact: true }).click();
	await add.getByRole('button', { name: 'Add webhook' }).click();
	const reveal = page.getByRole('dialog', { name: 'Signing secret' });
	await expect(reveal.getByLabel('The secret')).toHaveText(/\S{16,}/);
	await reveal.getByRole('button', { name: 'Done' }).click();
	await reveal.getByRole('button', { name: 'Close without copying' }).click();
	const row = page.getByRole('button', { name: /^Webhook 127\.0\.0\.2:9, sending/ });
	await expect(row).toContainText('comment events');
	await row.click();
	await page.getByRole('button', { name: 'Delete', exact: true }).click();
	await page.getByRole('button', { name: 'Delete webhook' }).click();
	await expect(row).toHaveCount(0);

	await page.goto('/settings#ci');
	const bot = `ci-${name}`;
	await page.getByRole('button', { name: 'Add rule' }).click();
	const trust = page.getByRole('dialog', { name: 'Trust CI jobs' });
	await trust.getByRole('radio', { name: 'GitHub' }).click();
	await trust.getByLabel('Which jobs').fill(`repo:e2e/${name}:ref:refs/heads/main`);
	await trust.getByLabel('Acts as').fill(bot);
	await trust.getByRole('radio', { name: 'read' }).click();
	await trust.getByRole('button', { name: 'Trust these jobs' }).click();
	const rule = page.getByRole('button', { name: `CI rule for ${bot}` });
	await expect(rule).toContainText('GitHub');
	const policies = async () => ((await (await api.get('/v1/ci/policies')).json()).policies as { principal: string; scope: string }[]).filter((p) => p.principal === bot);
	expect((await policies())[0].scope).toBe('read');
	await rule.click();
	await page.getByRole('button', { name: 'Remove rule' }).click();
	await expect(rule).toHaveCount(0);
	expect(await policies()).toHaveLength(0);
});
