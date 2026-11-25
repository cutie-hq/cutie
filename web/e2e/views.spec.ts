import { expect, newTicket, panel, search, tag, test, tokens } from './fixtures';

/*
 * Views and navigation: list, graph, the /tickets/<id> deep link and the
 * command palette, each once on its happy path. Policy: CLAUDE.md
 * "Verifying changes". Every spec makes its own tickets and searches down to them.
 */

test.beforeEach(async ({ signIn }) => signIn(tokens.admin));

test('the list renders, and a label filter (menu or pinned chip) or Reported by me narrows it', async ({ page, api }) => {
	const t = tag();
	await newTicket(api, { title: `Has the label ${t}`, labels: ['smoke:list'] });
	await newTicket(api, { title: `Has none ${t}` });
	// One filed by another principal, through a service token minted for it.
	const minted = await api.post('/v1/tokens', { data: { scope: 'write', principal: `bot-${t}`, name: t } });
	expect(minted.ok(), await minted.text()).toBe(true);
	const filed = await api.post('/v1/tickets', {
		headers: { Authorization: `Bearer ${(await minted.json()).token}` },
		data: { title: `Filed by a bot ${t}`, status: 'todo', priority: 3 }
	});
	expect(filed.ok(), await filed.text()).toBe(true);
	const row = (title: string) => page.getByRole('button').filter({ hasText: title });

	// Pin the label from its row in Settings → Labels (kept in this browser, so it survives the reload below).
	await page.goto('/settings');
	await page.getByRole('button', { name: 'Pin smoke:list', exact: true }).click();

	await page.goto('/list');
	await search(page, t);
	await expect(row(`Has the label ${t}`)).toBeVisible();
	await expect(row(`Has none ${t}`)).toBeVisible();

	// Reported by me: the bot's ticket drops out, and comes back.
	const mine = page.getByRole('button', { name: 'Reported by me' });
	await expect(row(`Filed by a bot ${t}`)).toBeVisible();
	await mine.click();
	await expect(row(`Filed by a bot ${t}`)).toHaveCount(0);
	await expect(row(`Has none ${t}`)).toBeVisible();
	await mine.click();
	await expect(row(`Filed by a bot ${t}`)).toBeVisible();

	await page.getByRole('button', { name: 'Labels' }).click();
	await page.getByRole('option', { name: 'smoke:list' }).click();
	await page.keyboard.press('Escape');
	await expect(row(`Has none ${t}`)).toHaveCount(0);
	await expect(row(`Has the label ${t}`)).toBeVisible();

	// The pinned chip is the same filter: on from the menu, and one click turns it off.
	const chip = page.getByRole('group', { name: 'Pinned labels' }).getByRole('button', { name: 'smoke:list' });
	await expect(chip).toHaveAttribute('aria-pressed', 'true');
	await chip.click();
	await expect(chip).toHaveAttribute('aria-pressed', 'false');
	await expect(row(`Has none ${t}`)).toBeVisible();
	await expect(page.getByRole('button', { name: 'Labels', exact: true })).toBeVisible();

	// x clears every filter, the search text included.
	await chip.click();
	await expect(chip).toHaveAttribute('aria-pressed', 'true');
	await page.keyboard.press('x');
	await expect(chip).toHaveAttribute('aria-pressed', 'false');
	await expect(page.locator('#search')).toHaveValue('');
});

test('the graph renders nodes and a dependency edge', async ({ page, api }) => {
	const t = tag();
	const b = await newTicket(api, { title: `Graph prerequisite ${t}` });
	const a = await newTicket(api, { title: `Graph dependent ${t}`, depends_on: [b] });

	await page.goto('/graph');
	await search(page, t);
	await expect(page.getByRole('button', { name: `${a} Graph dependent ${t}` })).toBeVisible();
	await expect(page.getByRole('button', { name: `${b} Graph prerequisite ${t}` })).toBeVisible();
	await expect(page.locator('path.edge').first()).toBeAttached();
});

test('a /tickets/<id> link opens the full ticket', async ({ page, api }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Linked ${t}`, body: 'Reached by its link.' });

	await page.goto(`/tickets/${id}`);
	const full = page.getByRole('dialog', { name: id });
	await expect(full.getByRole('textbox', { name: 'Title' })).toHaveValue(`Linked ${t}`);
	await expect(full.getByText('Reached by its link.')).toBeVisible();
});

test('the command palette jumps to a ticket', async ({ page, api }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Find me ${t}` });

	await page.goto('/board');
	await page.getByRole('button', { name: 'Command palette' }).click();
	await page.getByPlaceholder('Jump to a ticket, or type a command').fill(id);
	await page.getByRole('option', { name: new RegExp(`^${id} `) }).click();
	await expect(panel(page, id)).toBeVisible();
});
