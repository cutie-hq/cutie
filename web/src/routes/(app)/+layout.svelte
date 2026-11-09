<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { fmtId, parseId } from '$lib/types';
	import { board } from '$lib/store.svelte';
	import { HttpBackend } from '$lib/backend/http';
	import { onKey } from '$lib/keys';
	import Rail from '$lib/components/Rail.svelte';
	import TopBar from '$lib/components/TopBar.svelte';
	import TicketPanel from '$lib/components/TicketPanel.svelte';
	import TicketFull from '$lib/components/TicketFull.svelte';
	import CreateDialog from '$lib/components/CreateDialog.svelte';
	import CommandPalette from '$lib/components/CommandPalette.svelte';

	let { children } = $props();

	onMount(async () => {
		if (board.backend) return; // already running (client-side navigation)
		// VITE_QT_BACKEND=mock runs the in-browser simulator instead of qt serve.
		if (import.meta.env.VITE_QT_BACKEND === 'mock') {
			const { MockBackend } = await import('$lib/backend/mock');
			await board.init(new MockBackend(5000));
			// Test hook for driving the simulator from Playwright.
			(window as unknown as { __board: typeof board }).__board = board;
		} else {
			await board.init(new HttpBackend());
		}
	});

	$effect(() => {
		if (board.link === 'signed-out') goto('/signin');
	});

	$effect(() => {
		document.body.classList.toggle('sim-paused', board.sim.paused);
	});

	/*
	 * The open ticket lives in the query string so it can be shared:
	 * ?t=T-4 is the full view (what a shared link opens), ?t=T-4&view=panel
	 * the side panel. board.open/board.view stay the source of truth; these
	 * two effects keep the URL in step both ways.
	 */
	function syncUrl() {
		const n = board.open;
		const cur = page.url;
		const want = new URL(cur);
		want.searchParams.delete('t');
		want.searchParams.delete('view');
		if (n !== null) {
			want.searchParams.set('t', fmtId(n));
			if (board.view === 'panel') want.searchParams.set('view', 'panel');
		}
		if (want.search === cur.search) return;
		const opened = !!page.state.qtOpened;
		// Closing a ticket we opened pops its history entry, so Back after a
		// close doesn't reopen it.
		if (n === null && opened) return history.back();
		const opening = n !== null && !cur.searchParams.has('t');
		goto(want, {
			replaceState: !opening,
			keepFocus: true,
			noScroll: true,
			state: { qtOpened: opening || (n !== null && opened) }
		});
	}

	// URL → store: a cold load of a shared link, Back and Forward.
	let lastPath = '';
	let urlRead = $state(false);
	$effect(() => {
		if (!board.ready) return;
		const url = page.url;
		untrack(() => {
			urlRead = true;
			const n = parseId(url.searchParams.get('t'));
			const samePath = url.pathname === lastPath;
			lastPath = url.pathname;
			if (n === undefined) {
				// Back/Forward within a view closes; switching views (board ↔
				// list, settings) keeps the ticket open and re-adds it.
				if (board.open === null) return;
				if (samePath) board.closeTicket();
				else syncUrl();
				return;
			}
			const view = url.searchParams.get('view') === 'panel' ? 'panel' : 'full';
			if (board.open !== n || board.view !== view) board.openTicket(n, view);
		});
	});

	// Store → URL, once the URL has been read (a cold load's ?t= wins).
	$effect(() => {
		if (!board.ready || !urlRead) return;
		void board.open;
		void board.view;
		untrack(syncUrl);
	});
</script>

<svelte:window onkeydown={onKey} />

<div class="flex h-dvh">
	<Rail />
	<main class="flex min-w-0 flex-1 flex-col">
		<TopBar />
		<div class="min-h-0 flex-1">
			{#if board.ready}
				{@render children()}
			{:else if board.loadError}
				<div class="px-4 pt-6">
					<p class="font-medium">The board could not load.</p>
					<p class="mt-1 text-muted-ink">{board.loadError}</p>
					<button class="mt-3 font-medium text-signal hover:underline" onclick={() => location.reload()}>Try again</button>
				</div>
			{:else}
				<p class="px-4 pt-6 text-muted-ink">Loading the board...</p>
			{/if}
		</div>
	</main>
</div>

{#if board.ready && board.open !== null}
	{#if board.view === 'full'}
		<TicketFull n={board.open} />
	{:else}
		<TicketPanel n={board.open} />
	{/if}
{/if}
{#if board.ready}
	<CreateDialog />
	<CommandPalette />
{/if}
