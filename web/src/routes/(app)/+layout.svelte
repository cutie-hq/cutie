<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { afterNavigate, goto, onNavigate, pushState, replaceState } from '$app/navigation';
	import { page } from '$app/state';
	import { fmtId, linkedId, parseId } from '$lib/types';
	import { board } from '$lib/store.svelte';
	import { drafts } from '$lib/drafts.svelte';
	import { unkept } from '$lib/stash';
	import { toast } from 'svelte-sonner';
	import { HttpBackend } from '$lib/backend/http';
	import { onKey } from '$lib/keys';
	import { fromQuery, toQuery } from '$lib/share';
	import Rail from '$lib/components/Rail.svelte';
	import TopBar from '$lib/components/TopBar.svelte';
	import TicketPanel from '$lib/components/TicketPanel.svelte';
	import TicketFull from '$lib/components/TicketFull.svelte';
	import CreateDialog from '$lib/components/CreateDialog.svelte';
	import CommandPalette from '$lib/components/CommandPalette.svelte';
	import FirstProject from '$lib/components/FirstProject.svelte';
	import IdCopy from '$lib/components/IdCopy.svelte';
	import IdText from '$lib/components/IdText.svelte';
	import { phone } from '$lib/phone.svelte';
	import MobileTopBar from '$lib/components/mobile/MobileTopBar.svelte';
	import BottomNav from '$lib/components/mobile/BottomNav.svelte';
	import ProjectSheet from '$lib/components/mobile/ProjectSheet.svelte';
	import FilterSheet from '$lib/components/mobile/FilterSheet.svelte';
	import MoveSheet from '$lib/components/mobile/MoveSheet.svelte';
	import TicketSheet from '$lib/components/mobile/TicketSheet.svelte';
	import TicketPage from '$lib/components/mobile/TicketPage.svelte';
	import DemoBanner from '$lib/components/DemoBanner.svelte';
	import { demo, seed } from '$lib/demo';

	let { children } = $props();

	onMount(async () => {
		if (board.backend) return; // already running (client-side navigation)
		// VITE_CUTIE_BACKEND=mock runs the in-browser simulator instead of qt serve
		// (and the live demo, T-259).
		if (import.meta.env.VITE_CUTIE_BACKEND === 'mock') {
			const { MockBackend } = await import('$lib/backend/mock');
			await board.init(new MockBackend(seed));
			// Test hook for driving the simulator from Playwright.
			(window as unknown as { __board: typeof board }).__board = board;
		} else {
			await board.init(new HttpBackend());
		}
	});

	$effect(() => {
		// Sign-in returns here (a shared /tickets/AUTH-n link, say). `location`,
		// not `page.url`: an open ticket is a shallow route (pushState), which
		// page.url does not follow.
		if (board.link !== 'signed-out' || board.holdSignOut) return;
		// A local board (qt ui, T-199) has no sign-in: its key went stale (qt ui
		// restarted), and a reload shows qt ui's page saying to open the new link.
		if (board.local) location.reload();
		else goto('/signin?next=' + encodeURIComponent(location.pathname + location.search));
	});

	$effect(() => {
		document.body.classList.toggle('sim-paused', board.sim.paused);
	});

	/*
	 * Unsaved drafts (title, description, comment, new ticket) are kept in this
	 * browser and survive a reload: load them once the board (workspace and
	 * principal) is known. Leaving a ticket that holds an edit draft (opening
	 * another, closing it) keeps the draft and says so. Only a draft held in
	 * memory (too big to store, or no storage) makes the browser ask before
	 * unloading.
	 */
	$effect(() => {
		if (board.ready) untrack(() => drafts.boot());
	});

	let lastOpen: number | null = null;
	$effect(() => {
		const cur = board.open;
		const prev = lastOpen;
		lastOpen = cur;
		if (prev === null || prev === cur) return;
		if (!drafts.tickets().includes(prev)) return;
		toast(IdText, {
			componentProps: { n: prev, after: ' has unsaved changes' },
			description: 'Your draft is kept. Reopen the ticket to save or cancel it.',
			action: { label: 'Open', onClick: () => board.openTicket(prev) }
		});
	});

	function onBeforeUnload(e: BeforeUnloadEvent) {
		if (!unkept.size) return;
		e.preventDefault();
		e.returnValue = '';
	}

	/*
	 * An open ticket has its own URL, /tickets/AUTH-n, in the side panel and
	 * the full view alike (T-232); page.state.view says which. Opened in the
	 * app it is a shallow route (pushState) over the view, which stays
	 * mounted: opening pushes one entry, switching tickets or panel <-> full
	 * replaces it, and Back closes the ticket. Every /tickets URL keeps the
	 * view's query string. Loaded fresh, /tickets/[id] is a real route that
	 * draws the last board/list view behind the full view (a shared link has
	 * no panel to restore), and closing goes to that view. Switching view
	 * (TopBar, keys, palette, rail) with the panel open carries the panel over
	 * the new view, pushed anew. board.open/board.view stay the source of truth.
	 */
	const onTicketRoute = $derived(page.route.id === '/(app)/tickets/[id]');
	const nav = { keepFocus: true, noScroll: true } as const;
	const ticketUrl = (n: number) => `/tickets/${fmtId(n)}${location.search}`;

	// The panel ticket a view switch carries to the next route (not Back/Forward),
	// pushed once the navigation is done: SvelteKit sets page.state as it ends.
	// onNavigate, not beforeNavigate: it runs only for the navigation that lands,
	// and a second switch made while the first still loads skips beforeNavigate.
	let carry: number | null = null;
	onNavigate((n) => {
		const panel = board.open !== null && board.view === 'panel';
		carry = panel && n.type !== 'popstate' && n.to?.route.id !== '/(app)/tickets/[id]' ? board.open : null;
	});
	afterNavigate(() => {
		const n = carry;
		carry = null;
		if (n !== null && board.open === n && board.view === 'panel' && page.state.ticket === undefined) pushState(ticketUrl(n), { ticket: n, view: 'panel' });
	});

	// URL → store: a fresh load of /tickets/AUTH-n, Back and Forward.
	let urlRead = $state(false);
	$effect(() => {
		if (!board.ready) return;
		const routeId = onTicketRoute ? linkedId(page.params.id) : undefined;
		// A shallow entry's ticket comes from its URL (location: page.url stays the
		// view's): the number in its state is the page load's, and a reload numbers
		// tickets afresh, so Back or Forward into an older entry would open another.
		const shallow = page.state.ticket === undefined ? undefined : (linkedId(location.pathname.match(/^\/tickets\/([^/]+)$/)?.[1]) ?? page.state.ticket);
		const view = page.state.view ?? 'full';
		untrack(() => {
			urlRead = true;
			if (onTicketRoute) {
				if (routeId === undefined) goto(`/${board.lastView}${location.search}`, { ...nav, replaceState: true });
				else if (board.open !== routeId || board.view !== view) board.openTicket(routeId, view);
			} else if (shallow !== undefined) {
				if (board.open !== shallow || board.view !== view) board.openTicket(shallow, view);
			} else if (board.open !== null && !(carry === board.open && board.view === 'panel')) {
				board.closeTicket(); // Back popped the ticket, or the full view navigated away
			}
		});
	});

	// Store → URL, once the URL has been read (a fresh load's ticket wins).
	$effect(() => {
		if (!board.ready || !urlRead) return;
		const want = board.open;
		const view = board.view;
		untrack(() => {
			if (onTicketRoute) {
				// Closing leaves for the view behind; panel <-> full keeps the URL.
				if (want === null) goto(`/${board.lastView}${location.search}`, { ...nav, replaceState: true });
				else if (want !== parseId(page.params.id)) goto(ticketUrl(want), { ...nav, replaceState: true, state: { ticket: want, view } });
				else if ((page.state.view ?? 'full') !== view) replaceState('', { ticket: want, view });
				return;
			}
			const shallow = page.state.ticket;
			if (want === null) {
				if (shallow !== undefined) history.back();
			} else if (shallow === undefined) {
				pushState(ticketUrl(want), { ticket: want, view });
			} else if (shallow !== want || (page.state.view ?? 'full') !== view) {
				replaceState(ticketUrl(want), { ticket: want, view });
			}
		});
	});

	/*
	 * Shared-filters mode (T-233). A URL whose query string carries filters
	 * (share.ts) shows them, never this browser's saved ones; the mode lasts
	 * until the banner's ✕ or Keep these, both of which go to the bare path.
	 * A bare URL is always the viewer's own filters. The URL is read at load
	 * and as each real navigation (a link, a view switch, Back across pages)
	 * lands, before the page updates, so the rewrite below already agrees
	 * with it; never on a shallow one: closing a ticket pops back to the URL
	 * it was opened from, which predates the mode's edits since. Settings has
	 * no filters: a trip there keeps the mode (its links are bare, so a bare
	 * /settings never ends it), and its URL keeps the query for a reload.
	 */
	function readShared(url: URL) {
		const got = fromQuery(url.search);
		if (got === null) {
			if (board.shared && url.pathname !== '/settings') board.leaveShared();
		} else if (!board.shared || toQuery(got.shared, true) !== board.shareQuery) {
			board.applyShared(got.shared, got.bad);
		}
	}
	let sharedRead = false;
	/** The URL the rewrite below last navigated to: its arrival is not news (typing may have moved on). */
	let wrote: string | null = null;
	$effect(() => {
		if (!board.ready || sharedRead) return;
		sharedRead = true;
		untrack(() => readShared(page.url));
	});
	onNavigate((n) => {
		const to = n.to?.url;
		if (!sharedRead || !to) return;
		const self = wrote !== null && to.pathname + to.search + to.hash === wrote;
		wrote = null;
		if (!self) readShared(to);
	});

	// While the mode is on, edits rewrite the query string in place, and a
	// shallow pop (closing a ticket) gets it back. Over a shallow ticket
	// (pushState) the rewrite is shallow too; otherwise it is a replacing
	// navigation (the (app) routes have no load, so it only swaps the URL),
	// because only that updates the URL SvelteKit restores on Back. Settings
	// (hash-routed on a phone) only gets the query back, shallowly.
	$effect(() => {
		if (!board.ready || !board.shared) return;
		const want = board.shareQuery;
		void page.state;
		void page.url;
		untrack(() => {
			if (location.search === want) return;
			const url = location.pathname + want + location.hash;
			if (page.state.ticket !== undefined || page.url.pathname === '/settings') replaceState(url, page.state);
			else {
				wrote = url;
				goto(url, { ...nav, replaceState: true, state: page.state });
			}
		});
	});
</script>

<svelte:window onkeydown={onKey} onbeforeunload={onBeforeUnload} />
<IdCopy />

{#snippet body()}
	{#if board.ready && !board.projects.length && page.url.pathname !== '/settings'}
		<FirstProject />
	{:else if board.ready}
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
{/snippet}

{#if demo}<DemoBanner />{/if}
<!-- The shells fill the viewport below the demo's banner (--demo-top; unset, so 0, outside the demo). -->
{#if phone.current}
	<!-- Phone (T-166): a top bar on the ticket views, the page, and the view switcher at the bottom. Settings draws its own header. -->
	<div class="flex h-[calc(100dvh-var(--demo-top,0px))] flex-col bg-ground">
		<Rail />
		{#if page.url.pathname !== '/settings'}<MobileTopBar />{/if}
		<main class="min-h-0 flex-1">
			{@render body()}
		</main>
		<BottomNav />
	</div>
	{#if board.ready}
		<ProjectSheet />
		<FilterSheet />
		<MoveSheet />
	{/if}
{:else}
	<div class="flex h-[calc(100dvh-var(--demo-top,0px))]">
		<Rail />
		<main class="flex min-w-0 flex-1 flex-col">
			<TopBar />
			<div class="min-h-0 flex-1">
				{@render body()}
			</div>
		</main>
	</div>
{/if}

{#if board.ready && board.open !== null && phone.current}
	{#if board.view === 'full'}
		<TicketPage n={board.open} />
	{:else}
		<TicketSheet n={board.open} />
	{/if}
{:else if board.ready && board.open !== null}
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
