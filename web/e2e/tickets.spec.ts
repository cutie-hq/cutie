import type { Page } from '@playwright/test';
import { card, expect, fitsWidth, newTicket, panel, search, tag, test, ticketJson, tokens } from './fixtures';

/*
 * The ticket detail panel: one happy path per interaction, plus the cycle
 * rejection (a pinned failure). Policy: AGENTS.md "Verifying changes".
 * Every spec makes its own tickets and searches the board down to them.
 */

test.beforeEach(async ({ signIn }) => signIn(tokens.admin));

/** Load the board scoped to `t`'s tickets and open `id` in the side panel. */
async function open(page: Page, t: string, id: string) {
	await page.goto('/board');
	await search(page, t);
	await card(page, id).click();
	await expect(panel(page, id)).toBeVisible();
	return panel(page, id);
}

/** Pick ticket `id` in an open ticket picker. */
async function pick(page: Page, id: string) {
	await page.getByPlaceholder(/by ID or title/).fill(id);
	await page.getByRole('option', { name: new RegExp(`^${id} `) }).click();
}

test('edit title, body, priority, status, assignee and labels in the panel', async ({ page, api }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Edit me ${t}` });
	const p = await open(page, t, id);
	const got = () => ticketJson(api, id);
	// The panel has the ticket's URL, as the full view does (T-232).
	await expect(page).toHaveURL(new RegExp(`/tickets/${id}$`));

	// The id's copy button (shown on hover) puts the bare id on the clipboard.
	await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
	await p.locator('header [data-tid]').hover();
	await page.getByRole('button', { name: `Copy ${id}` }).click();
	await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(id);

	await p.getByRole('textbox', { name: 'Title' }).fill(`Edited ${t}`);
	await p.getByRole('textbox', { name: 'Title' }).press('Enter');
	await expect.poll(async () => (await got()).title).toBe(`Edited ${t}`);

	// Cancel discards a draft; nothing is sent.
	await p.getByRole('textbox', { name: 'Title' }).fill(`Discarded ${t}`);
	await expect(p.getByText('Unsaved draft')).toBeVisible();
	await p.getByRole('button', { name: 'Cancel' }).click();
	await expect(p.getByRole('textbox', { name: 'Title' })).toHaveValue(`Edited ${t}`);
	expect((await got()).title).toBe(`Edited ${t}`);

	// A draft survives a reload: the field reopens in edit mode, marked with its time.
	await p.getByRole('textbox', { name: 'Title' }).fill(`Kept ${t}`);
	await page.reload();
	await open(page, t, id);
	await expect(p.getByRole('textbox', { name: 'Title' })).toHaveValue(`Kept ${t}`);
	await expect(p.getByText(/Unsaved draft · from /)).toBeVisible();
	await p.getByRole('button', { name: 'Save' }).click();
	await expect.poll(async () => (await got()).title).toBe(`Kept ${t}`);

	await p.getByRole('button', { name: 'Add the spec an agent needs to do this work.' }).click();
	await p.getByPlaceholder(/Add the spec/).fill('The smoke body.');
	await p.getByRole('button', { name: 'Save' }).click();
	await expect(p.getByText('The smoke body.')).toBeVisible();
	await expect.poll(async () => (await got()).body).toBe('The smoke body.');

	await p.getByRole('radio', { name: 'P0' }).click();
	await expect.poll(async () => (await got()).priority ?? 0).toBe(0);

	await p.getByRole('combobox').filter({ hasText: 'Todo' }).click();
	await page.getByRole('option', { name: 'In review' }).click();
	await expect.poll(async () => (await got()).status).toBe('in_review');

	// Assignee: members only, with an Assign to me shortcut. The reporter is shown.
	await expect(p.getByText('Reporter')).toBeVisible();
	await p.getByRole('button', { name: 'Assignee' }).click();
	await page.getByRole('option', { name: 'Assign to me' }).click();
	await expect.poll(async () => (await got()).assignee).toBe('e2e-admin');
	await p.getByRole('button', { name: 'Assignee' }).click();
	await page.getByRole('option', { name: 'Unassigned' }).click();
	await expect.poll(async () => (await got()).assignee ?? '').toBe('');

	// A label of its own: the server is shared, so a fixed name exists after the first run.
	const label = `smoke:${t}`;
	await p.getByRole('button', { name: 'Label' }).click();
	await page.getByPlaceholder('Find or create a label').fill(label);
	await page.getByRole('option', { name: `Create “${label}”` }).click();
	await p.getByRole('button', { name: 'Label' }).click(); // close the picker (Esc would close the panel too)
	await expect.poll(async () => (await got()).labels).toEqual([label]);
	await p.getByRole('button', { name: `Remove ${label}` }).click();
	await expect.poll(async () => (await got()).labels ?? []).toEqual([]);
});

test('add a comment, then delete it', async ({ page, api }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Comment on me ${t}` });
	const p = await open(page, t, id);
	const comments = async () => (await api.get(`/v1/tickets/${id}/comments`)).text();

	const box = p.getByPlaceholder('Leave a note for the next agent or person');

	// An unposted comment survives a reload; Discard clears it.
	await box.fill(`Unsent ${t}`);
	await page.reload();
	await open(page, t, id);
	await expect(box).toHaveValue(`Unsent ${t}`);
	await p.getByRole('button', { name: 'Discard', exact: true }).click();
	await expect(box).toHaveValue('');

	await box.fill(`Smoke note ${t}`);
	await p.getByRole('button', { name: 'Comment', exact: true }).click();
	await expect(box).toHaveValue('');
	await expect(p.getByText(`Smoke note ${t}`)).toBeVisible();
	await expect.poll(comments).toContain(`Smoke note ${t}`);

	await p.getByRole('button', { name: 'Delete', exact: true }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Delete comment' }).click();
	await expect(p.getByText(`Smoke note ${t}`)).toHaveCount(0);
	await expect.poll(comments).not.toContain(`Smoke note ${t}`);
});

test('phone: the ticket sheet posts a comment from the pinned box, sets priority, and opens as a page', async ({ api, phone }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Phone ticket ${t}` });
	const page = await phone(tokens.admin);
	await page.goto('/board');
	await page.getByRole('button', { name: 'Filters' }).click();
	await page.getByRole('searchbox', { name: 'Search title, body or ID' }).fill(t);
	await page.getByRole('button', { name: /^Show 1 ticket$/ }).click();
	await page.getByRole('tab', { name: /^Todo/ }).click();
	await card(page, id).click();
	const sheet = page.getByRole('dialog', { name: `${id} details` });
	await expect(sheet).toBeVisible();

	await sheet.getByRole('button', { name: 'Priority: P3' }).click();
	await page.getByRole('radio', { name: /^P1/ }).click();
	await expect.poll(async () => (await ticketJson(api, id)).priority).toBe(1);

	await sheet.getByRole('textbox', { name: 'Comment' }).fill(`From a phone ${t}`);
	await sheet.getByRole('button', { name: 'Post' }).click();
	await expect(sheet.getByText(`From a phone ${t}`)).toBeVisible();
	await expect.poll(async () => (await api.get(`/v1/tickets/${id}/comments`)).text()).toContain(`From a phone ${t}`);

	await sheet.getByRole('button', { name: 'Open as a page' }).click();
	await expect(page).toHaveURL(new RegExp(`/tickets/${id}$`));
	await expect(page.getByRole('region', { name: `${id} details` })).toBeVisible();
	await fitsWidth(page);
	await page.getByRole('button', { name: 'Board' }).first().click();
	await expect(page).toHaveURL(/\/board$/);
});

test('a URL link shows; attach a file, download it, then remove it', async ({ page, api }) => {
	const t = tag();
	const mr = `https://git.example.com/g/r/-/merge_requests/${t}`;
	const id = await newTicket(api, { title: `Attach to me ${t}`, links: [{ type: 'mr', url: mr }] });
	const p = await open(page, t, id);
	// A URL link (here a merge request) shows beside attachments and opens in a new tab.
	await expect(p.getByRole('link', { name: mr })).toHaveAttribute('target', '_blank');
	const attachments = async () => ((await ticketJson(api, id)).attachments ?? []).map((a: { name: string }) => a.name);

	await p.getByLabel('Attach files').setInputFiles({ name: `notes-${t}.txt`, mimeType: 'text/plain', buffer: Buffer.from(`hello ${t}`) });
	const link = p.getByRole('link', { name: `notes-${t}.txt` });
	await expect(link).toBeVisible();
	await expect.poll(attachments).toEqual([`notes-${t}.txt`]);
	const download = await (await api.get((await link.getAttribute('href'))!)).text();
	expect(download).toBe(`hello ${t}`);

	await p.getByRole('button', { name: `Remove notes-${t}.txt` }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Remove attachment' }).click();
	await expect(link).toHaveCount(0);
	await expect.poll(attachments).toEqual([]);
});

test('add a dependency (blocked), a cycle is refused, remove it (unblocked)', async ({ page, api }) => {
	const t = tag();
	const b = await newTicket(api, { title: `Prerequisite ${t}` });
	const a = await newTicket(api, { title: `Dependent ${t}` });
	const blocked = 'Blocked by 1 open ticket';

	let p = await open(page, t, a);
	await p.getByRole('button', { name: 'Add dependency' }).click();
	await pick(page, b);
	await expect(p.getByText(blocked)).toBeVisible();
	await expect.poll(async () => (await ticketJson(api, a)).depends_on).toEqual([b]);

	// The pinned failure: b depending on a would close a loop, and the toast names it.
	await p.getByRole('button', { name: b, exact: true }).click();
	p = panel(page, b);
	await p.getByRole('button', { name: 'Add dependency' }).click();
	await pick(page, a);
	await expect(page.getByText(`dependency would create a cycle: ${b} → ${a} → ${b}`)).toBeVisible();
	expect((await ticketJson(api, b)).depends_on).toBeUndefined();

	await p.getByRole('button', { name: a, exact: true }).click();
	p = panel(page, a);
	await p.getByRole('button', { name: `Remove dependency on ${b}` }).click();
	await expect(p.getByText(blocked)).toHaveCount(0);
	await expect.poll(async () => (await ticketJson(api, a)).depends_on).toBeUndefined();
});

test('set and clear a parent; the epic shows its progress', async ({ page, api }) => {
	const t = tag();
	const epic = await newTicket(api, { title: `Epic ${t}` });
	const child = await newTicket(api, { title: `Child ${t}` });

	// The card by its own label: the child's parent chip and breadcrumb carry the epic's name too.
	const epicCard = page.getByLabel(`${epic} Epic ${t}`, { exact: true });

	const p = await open(page, t, child);
	await p.getByRole('button', { name: 'Add to an epic' }).click();
	await pick(page, epic);
	await expect(epicCard).toContainText('0/1 done');
	await expect.poll(async () => (await ticketJson(api, child)).parent).toBe(epic);

	await p.getByRole('button', { name: `Remove from ${epic}` }).click();
	await expect(epicCard).not.toContainText('done');
	await expect.poll(async () => (await ticketJson(api, child)).parent).toBeUndefined();
});

test('an admin deletes a ticket', async ({ page, api }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Delete me ${t}` });
	const p = await open(page, t, id);

	await p.getByRole('button', { name: 'Delete ticket' }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Delete ticket' }).click();
	await expect(card(page, id)).toHaveCount(0);
	await expect.poll(async () => (await api.get(`/v1/tickets/${id}`)).status()).toBe(404);
});
