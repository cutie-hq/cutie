import type { Page } from '@playwright/test';
import { card, column, expect, test, tokens } from './fixtures';
import { seed } from './global-setup';

/*
 * The UI smoke suite: one happy path per spec, plus read-only. Each spec uses
 * its own seeded ticket (SMK-n is seed[n-1]) or creates its own, so the
 * specs don't depend on each other's order.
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

test('sign in with a token and see the seeded board', async ({ page }) => {
	await page.goto('/signin');
	await page.getByLabel('API token').fill(tokens.admin);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await expect(page).toHaveURL(/\/board$/);
	await expect(card(page, 'SMK-1')).toContainText(seed[0].title);
	await expect(column(page, 'Todo')).toBeVisible();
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

test('create a ticket from the UI; the API has it', async ({ page, api, signIn }) => {
	const title = `Created in the UI ${Date.now()}`;
	await signIn(tokens.admin);
	await page.goto('/board');
	await page.getByRole('button', { name: 'New ticket' }).click();
	await page.getByRole('textbox', { name: 'Title' }).fill(title);
	await page.getByRole('button', { name: 'Create ticket' }).click();

	await expect(page.getByRole('button', { name: new RegExp(`^SMK-\\d+ ${title}$`) })).toBeVisible();
	await expect.poll(async () => (await api.get('/v1/tickets')).text()).toContain(title);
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
	await expect(page.getByRole('button', { name: 'New ticket' })).toHaveCount(0);

	// Cards don't drag: a drag would clone the card into a ghost under the pointer.
	await drag(page, 'SMK-3', 'In progress', () => expect(card(page, 'SMK-3')).toHaveCount(1));
});
