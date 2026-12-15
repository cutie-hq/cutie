import { card, expect, fitsWidth, newTicket, panel, search, tag, test, tokens } from './fixtures';
import { fromQuery, toQuery, type Shared } from '../src/lib/share';

/*
 * Views and navigation: list, graph, the /tickets/<id> deep link and the
 * command palette, each once on its happy path. Policy: AGENTS.md
 * "Verifying changes". Every spec makes its own tickets and searches down to them.
 */

test.beforeEach(async ({ signIn }) => signIn(tokens.admin));

test('the list renders, and a label filter (menu or pinned chip) or Reported by me narrows it', async ({ page, api }) => {
	const t = tag();
	await newTicket(api, { title: `Has the label ${t}`, labels: ['smoke:list'] });
	await newTicket(api, { title: `Has none ${t}` });
	// One filed by another principal, through its token (qt admin made it).
	const filed = await api.post('/v1/tickets', {
		headers: { Authorization: `Bearer ${tokens.bot}` },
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

test('share links: the filter query string round-trips, readable, and an empty shared view stays marked', () => {
	const full: Shared = {
		project: 'T',
		q: 'lease expiry',
		labels: ['area:api', 'kind:bug', 'team:a/b'],
		assignee: 'anna',
		reporter: 'brendan',
		priority: 1,
		epic: 'T-12',
		hideEpics: true,
		sort: 'id'
	};
	const q = toQuery(full);
	expect(q).toBe('?project=T&q=lease%20expiry&labels=area:api,kind:bug,team:a/b&assignee=anna&reporter=brendan&priority=1&epic=T-12&hide_epics=1&sort=id');
	expect(fromQuery(q)).toEqual({ shared: full, bad: [] });
	// Unassigned is `-`, as the API spells it; P0 is a value, not a default.
	expect(toQuery({ assignee: '', priority: 0 })).toBe('?assignee=-&priority=0');
	expect(fromQuery('?assignee=-&priority=0')).toEqual({ shared: { assignee: '', priority: 0 }, bad: [] });
	// Nothing set: a bare URL, unless the shared mode keeps its marker (x in that mode).
	expect(toQuery({})).toBe('');
	expect(toQuery({}, true)).toBe('?shared=1');
	expect(toQuery(full, true)).toBe(q);
	expect(fromQuery('?shared=1')).toEqual({ shared: {}, bad: [] });
	// No share key: not a shared view. A value that can't be a filter is named.
	expect(fromQuery('')).toBeNull();
	expect(fromQuery('?next=/board')).toBeNull();
	expect(fromQuery('?priority=7&sort=size')).toEqual({ shared: {}, bad: ['priority 7', 'sort size'] });
	// The query is already in the form the browser keeps (the layout compares it with location.search).
	const odd: Shared = { q: `don't (a+b) "x" #1 ~*!é`, labels: ['team:a/b'] };
	expect(new URL('http://h/board' + toQuery(odd)).search).toBe(toQuery(odd));
	expect(fromQuery(toQuery(odd))).toEqual({ shared: odd, bad: [] });
});

test('a copied link opens its filters in shared mode, kept across views and through x; ✕ brings back your own', async ({ page, api }) => {
	const t = tag();
	const labelled = await newTicket(api, { title: `Shared label ${t}`, labels: ['smoke:share'] });
	const other = await newTicket(api, { title: `Not in the link ${t}` });
	await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
	const mine = page.getByRole('button', { name: 'Reported by me' });
	const banner = page.getByRole('region', { name: 'Shared filters' });

	await page.goto('/board');
	await search(page, t);
	await page.getByRole('button', { name: 'Labels' }).click();
	await page.getByRole('option', { name: 'smoke:share' }).click();
	await page.keyboard.press('Escape');
	await expect(card(page, other)).toHaveCount(0);
	await page.getByRole('button', { name: 'Copy link' }).click();
	const link = await page.evaluate(() => navigator.clipboard.readText());
	expect(link).toMatch(new RegExp(`/board\\?q=${t}&labels=smoke:share$`));

	// Your own saved filters, now: only Reported by me.
	await page.keyboard.press('x');
	await expect(page.locator('#search')).toHaveValue('');
	await mine.click();
	await expect(mine).toHaveAttribute('aria-pressed', 'true');

	await page.goto(link);
	await expect(banner).toBeVisible();
	await expect(page.locator('#search')).toHaveValue(t);
	await expect(mine).toHaveAttribute('aria-pressed', 'false');
	await expect(card(page, labelled)).toBeVisible();
	await expect(card(page, other)).toHaveCount(0);

	// Switching view keeps the shared filters and the banner.
	await page.keyboard.press('l');
	await expect(page).toHaveURL(/\/list\?q=.*&labels=smoke:share$/);
	await expect(banner).toBeVisible();
	await expect(page.getByRole('button').filter({ hasText: `Shared label ${t}` })).toBeVisible();
	await expect(page.getByRole('button').filter({ hasText: `Not in the link ${t}` })).toHaveCount(0);

	// Clearing them stays in the mode: the URL keeps its marker.
	await page.keyboard.press('x');
	await expect(page).toHaveURL(/\/list\?shared=1$/);
	await expect(banner).toBeVisible();

	// ✕: the bare path, and your own filters back, unchanged.
	await banner.getByRole('button', { name: 'Close the shared view' }).click();
	await expect(page).toHaveURL(/\/list$/);
	await expect(banner).toHaveCount(0);
	await expect(mine).toHaveAttribute('aria-pressed', 'true');
});

test('phone: the list groups by status; a label filter chip narrows it and removes; a row opens its ticket', async ({ api, phone }) => {
	const t = tag();
	const labelled = await newTicket(api, { title: `Phone labelled ${t}`, labels: ['smoke:phone'] });
	await newTicket(api, { title: `Phone plain ${t}`, status: 'backlog' });
	const page = await phone(tokens.admin);
	await page.goto('/list');
	const row = (title: string) => page.getByRole('button', { name: new RegExp(`${title}$`) });

	await page.getByRole('button', { name: 'Filters' }).click();
	const sheet = page.getByRole('dialog', { name: 'Filters' });
	await sheet.getByRole('searchbox').fill(t);
	await sheet.getByRole('button', { name: 'smoke:phone' }).click();
	await sheet.getByRole('button', { name: /^Show 1 ticket$/ }).click();
	await expect(page.getByRole('button', { name: /^Todo/, expanded: true })).toBeVisible();
	await expect(row(`Phone labelled ${t}`)).toBeVisible();
	await expect(row(`Phone plain ${t}`)).toHaveCount(0);
	await fitsWidth(page);

	await page.getByRole('button', { name: 'Remove filter smoke:phone' }).click();
	await expect(row(`Phone plain ${t}`)).toBeVisible();
	await row(`Phone labelled ${t}`).click();
	await expect(page.getByLabel(`${labelled} details`)).toBeVisible();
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

test('the agent view gives a claiming agent a desk with the ticket\'s block, scores its passed outcome on the tickets in view; the block opens the ticket', async ({ page, api }) => {
	const t = tag();
	const id = await newTicket(api, { title: `Held by the bot ${t}`, labels: ['area:smoke', 'kind:bug'] });
	const bot = { Authorization: `Bearer ${tokens.bot}` };
	const claimed = await api.post('/v1/tickets/claim', { headers: bot, data: { ids: [id] } });
	expect(claimed.ok(), await claimed.text()).toBe(true);

	await page.goto('/agents');
	// The big number is the desk's score (T-203): its passed outcomes on the
	// tickets in view, so with the view searched down to this ticket it starts
	// at 0, a passed outcome comment adds one, live, and another view drops it.
	await search(page, t);
	const desk = page.getByRole('article', { name: /^e2e-bot: \d+ stages? passed, 1 held$/ });
	await expect(desk).toBeVisible();
	await expect(desk.locator('[data-score]')).toHaveText('0');
	const posted = await api.post(`/v1/tickets/${id}/comments`, { headers: bot, data: { body: 'Stage done.', outcome: 'passed' } });
	expect(posted.ok(), await posted.text()).toBe(true);
	await expect(desk.locator('[data-score]')).toHaveText('1');
	await search(page, tag());
	await expect(page.getByRole('article', { name: /^e2e-bot: 0 stages passed, 0 held$/ })).toBeVisible();
	await search(page, t);
	await expect(desk.locator('[data-score]')).toHaveText('1');
	await desk.getByRole('button', { name: `${id} Held by the bot ${t}` }).click();
	await expect(panel(page, id)).toBeVisible();
});

test('phone: the graph shows an epic in waves, says what runs after what, its longest chain and one ticket\'s chain', async ({ api, phone }) => {
	const t = tag();
	const epic = await newTicket(api, { title: `Phone epic ${t}` });
	const first = await newTicket(api, { title: `First ${t}`, parent: epic });
	const second = await newTicket(api, { title: `Second ${t}`, parent: epic, depends_on: [first] });
	const page = await phone(tokens.admin);
	await page.goto('/graph');
	await page.getByRole('button', { name: /^Epic: .*Pick another$/ }).click();
	const sheet = page.getByRole('dialog', { name: 'Pick an epic' });
	await sheet.getByRole('searchbox', { name: 'Find an epic' }).fill(t);
	await sheet.getByRole('button', { name: new RegExp(`${epic}`) }).click();

	const wave = (n: number) => page.getByRole('region', { name: `Wave ${n}` });
	await expect(wave(1).getByRole('button', { name: new RegExp(`^${first} `) })).toBeVisible();
	await expect(wave(2).getByRole('button', { name: new RegExp(`^${second} `) })).toContainText(`after ${first}`);
	await page.getByRole('button', { name: 'Longest chain' }).click();
	await expect(page.getByText('Longest chain: 2 tickets.')).toBeVisible();
	await fitsWidth(page);

	await wave(2).getByRole('button', { name: new RegExp(`^${second} `) }).click();
	await expect(page.getByRole('heading', { name: `What ${second} waits on` })).toBeVisible();
	await expect(page.getByRole('button', { name: new RegExp(`${first}.*First ${t}`) })).toBeVisible();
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
