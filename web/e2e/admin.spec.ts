import type { Page } from '@playwright/test';
import { column, expect, test, tokens } from './fixtures';

/*
 * Admin and onboarding: statuses in Settings, and a fresh workspace's first
 * project. Policy: CLAUDE.md "Verifying changes". The status spec adds a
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
