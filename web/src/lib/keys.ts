import { goto } from '$app/navigation';
import { page } from '$app/state';
import { board } from '$lib/store.svelte';
import type { Priority } from '$lib/types';

/*
 * Keyboard map. Single keys work anywhere except while typing or inside a
 * menu/dialog; ⌘K always opens the palette.
 *
 *   j/k ↑/↓  move selection      ←/→  move between columns (board)
 *   enter    open ticket         esc  close / clear
 *   c        new ticket          /    filter
 *   b / l    board / list        [ ]  move to previous / next status
 *   g        graph
 *   1–4      set priority P0–P3   f    full view / side panel
 *
 * Inside the full view (a dialog) only f works, so it toggles back.
 */

function boardMove(dx: number, dy: number) {
	const cols = board.ordered.filter((s) => !board.collapsed.has(s.id) && (board.columns.get(s.id)?.length ?? 0) > 0);
	if (!cols.length) return;
	const sel = board.selected;
	let ci = cols.findIndex((s) => sel !== null && board.columns.get(s.id)!.includes(sel));
	if (ci < 0) return select(board.columns.get(cols[0].id)![0]);
	let ids = board.columns.get(cols[ci].id)!;
	let i = ids.indexOf(sel!);
	if (dx) {
		ci = Math.max(0, Math.min(cols.length - 1, ci + dx));
		ids = board.columns.get(cols[ci].id)!;
		i = Math.min(i, ids.length - 1);
	} else {
		i = Math.max(0, Math.min(ids.length - 1, i + dy));
	}
	select(ids[i]);
}

function listMove(dy: number) {
	const ids = board.listRows.flatMap((r) => (r.kind === 'ticket' ? [r.n] : []));
	if (!ids.length) return;
	const i = board.selected === null ? -1 : ids.indexOf(board.selected);
	select(ids[Math.max(0, Math.min(ids.length - 1, i < 0 ? 0 : i + dy))]);
}

function select(n: number | undefined) {
	if (n === undefined) return;
	board.selected = n;
	if (board.open !== null) board.open = n;
}

export function onKey(e: KeyboardEvent) {
	const mod = e.metaKey || e.ctrlKey;
	if (mod && e.key.toLowerCase() === 'k') {
		e.preventDefault();
		board.palette = !board.palette;
		return;
	}
	const el = e.target instanceof Element ? e.target : document.body;
	if (el.closest('input, textarea, select, [contenteditable="true"], [role="menu"], [role="listbox"]')) return;
	if (board.palette || board.creating || mod || e.altKey) return;
	const dialog = el.closest('[role="dialog"]');
	if (dialog) {
		if (e.key === 'f' && dialog.hasAttribute('data-ticket-full')) {
			e.preventDefault();
			board.toggleView();
		}
		return;
	}

	// The view shown: page.url, not location (an open ticket puts /tickets/AUTH-n in the address bar, a shallow
	// route over the view), and on the real /tickets/[id] route (a fresh load) the last view drawn behind it.
	const view = page.url.pathname.startsWith('/tickets/') ? `/${board.lastView}` : page.url.pathname;
	const onBoard = view === '/board';
	const onList = view === '/list';
	const sel = board.selected;
	let handled = true;

	switch (e.key) {
		case '/':
			document.getElementById('search')?.focus();
			break;
		case 'c':
			if (board.canCreate) board.creating = true;
			else handled = false;
			break;
		case 'x':
			board.clearFilters();
			break;
		case 'b':
			goto(board.viewHref('/board'));
			break;
		case 'l':
			goto(board.viewHref('/list'));
			break;
		case 'g':
			goto(board.viewHref('/graph'));
			break;
		case 'a':
			goto(board.viewHref('/agents'));
			break;
		case 'Escape':
			if (board.open !== null) board.closeTicket();
			else board.selected = null;
			break;
		case 'f':
			if (board.open !== null) board.toggleView();
			else handled = false;
			break;
		case 'Enter':
			// A focused button or link activates itself; Enter opens the selection only elsewhere.
			if (el.closest('button, a[href]')) handled = false;
			else if (sel !== null) board.openTicket(sel);
			break;
		case 'j':
		case 'ArrowDown':
			if (onBoard) boardMove(0, 1);
			else if (onList) listMove(1);
			else handled = false;
			break;
		case 'k':
		case 'ArrowUp':
			if (onBoard) boardMove(0, -1);
			else if (onList) listMove(-1);
			else handled = false;
			break;
		case 'ArrowLeft':
		case 'ArrowRight':
			if (onBoard) boardMove(e.key === 'ArrowLeft' ? -1 : 1, 0);
			else handled = false;
			break;
		case '[':
		case ']':
			if (sel !== null) board.step(sel, e.key === '[' ? -1 : 1);
			break;
		case '1':
		case '2':
		case '3':
		case '4':
			if (sel !== null) board.patch(sel, { priority: (Number(e.key) - 1) as Priority });
			break;
		default:
			handled = false;
	}
	if (handled) e.preventDefault();
}
