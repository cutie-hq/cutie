<!--
	The phone board (T-166): one status at a time. Status tabs on top, swipe
	the cards sideways for the next or previous status. It opens on the status
	last viewed in this browser (decision 894), stored per workspace by status
	id, else on the first active status. Cards are the desktop TicketCard,
	windowed by the same VirtualList, so 20k tickets cost what one column does.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { board, CARD_ROW, COLUMN_PAD } from '$lib/store.svelte';
	import { statusLabel } from '$lib/types';
	import VirtualList from '../VirtualList.svelte';
	import TicketCard from '../TicketCard.svelte';
	import FilterChips from './FilterChips.svelte';

	const key = $derived(`cutie.phoneStatus:${board.workspace}`);

	function stored(k: string): number | null {
		try {
			const v = Number(localStorage.getItem(k));
			return Number.isInteger(v) && v > 0 ? v : null;
		} catch {
			return null;
		}
	}

	let picked = $state<number | null>(untrack(() => stored(key)));
	// A remembered status that no longer exists (deleted) falls back too.
	const current = $derived.by(() => {
		if (picked !== null && board.statusById.has(picked)) return picked;
		return (board.ordered.find((s) => s.category === 'active') ?? board.ordered[0])?.id ?? null;
	});

	function pick(id: number) {
		picked = id;
		try {
			localStorage.setItem(key, String(id));
		} catch {
			// storage unavailable: this visit still works
		}
	}

	const index = $derived(board.ordered.findIndex((s) => s.id === current));
	const status = $derived(board.ordered[index]);
	const next = $derived(board.ordered[(index + 1) % board.ordered.length]);
	const ids = $derived(current === null ? [] : (board.columns.get(current) ?? []));
	const total = $derived(current === null ? undefined : board.totals.get(current));

	const hint = $derived.by(() => {
		if (!status || !total) return '';
		if (status.category === 'active') return `${total.leased.toLocaleString()} leased by agents`;
		// The ready column also counts its leases, as the desktop column header does.
		if (status.id === board.readyStatusId && total.leased)
			return `${total.leased.toLocaleString()} leased · ${total.ready.toLocaleString()} ready to claim`;
		if (status.category === 'todo') return `${total.ready.toLocaleString()} ready to claim`;
		return 'Newest first';
	});

	// Keep the selected tab in view.
	let tabs = $state<HTMLElement | null>(null);
	$effect(() => {
		void current;
		tabs?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest', inline: 'center' });
	});
	// A new status starts at the top.
	let scroller = $state<HTMLElement | null>(null);
	$effect(() => {
		void current;
		if (scroller) scroller.scrollTop = 0;
	});

	/*
	 * Swipe: a horizontal-dominant move of more than 56 px. The list keeps
	 * `touch-action: pan-y`, so vertical scrolling stays the browser's.
	 */
	let swipe: { x: number; y: number; id: number } | null = null;
	let swallow = false;
	function down(e: PointerEvent) {
		if (e.pointerType === 'mouse') return;
		swipe = { x: e.clientX, y: e.clientY, id: e.pointerId };
	}
	function up(e: PointerEvent) {
		if (!swipe || e.pointerId !== swipe.id) return;
		const dx = e.clientX - swipe.x;
		const dy = e.clientY - swipe.y;
		swipe = null;
		if (Math.abs(dx) < 56 || Math.abs(dx) < 1.5 * Math.abs(dy) || board.ordered.length < 2) return;
		const i = (index + (dx < 0 ? 1 : -1) + board.ordered.length) % board.ordered.length;
		swallow = true;
		setTimeout(() => (swallow = false), 0);
		pick(board.ordered[i].id);
	}

	function keys(e: KeyboardEvent) {
		const d = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
		if (!d) return;
		e.preventDefault();
		const i = (index + d + board.ordered.length) % board.ordered.length;
		pick(board.ordered[i].id);
		tabs?.querySelector<HTMLElement>(`[data-status="${board.ordered[i].id}"]`)?.focus();
	}
</script>

<div class="flex h-full flex-col">
	<div
		bind:this={tabs}
		role="tablist"
		aria-label="Statuses"
		tabindex="-1"
		onkeydown={keys}
		class="flex shrink-0 gap-0.5 overflow-x-auto border-b border-hairline px-2 [scrollbar-width:none]"
	>
		{#each board.ordered as s (s.id)}
			{@const on = s.id === current}
			{@const t = board.totals.get(s.id)}
			<button
				role="tab"
				data-status={s.id}
				aria-selected={on}
				aria-controls="phone-column"
				tabindex={on ? 0 : -1}
				onclick={() => pick(s.id)}
				class="flex h-11 shrink-0 items-center gap-1.5 px-2.5 text-[15px] whitespace-nowrap {on
					? 'font-semibold text-ink shadow-[inset_0_-2px_0_var(--ink)]'
					: 'font-medium text-muted-ink'}"
			>
				<span class="h-[13px] w-[3px] rounded-full" style:background="var(--cat-{s.category})"></span>
				{statusLabel(s)}
				<span class="tnum text-[13px] font-normal text-muted-ink">
					{(board.filtering ? (board.columns.get(s.id)?.length ?? 0) : (t?.all ?? 0)).toLocaleString()}
				</span>
			</button>
		{/each}
	</div>

	<FilterChips />

	{#if status}
		<div class="flex shrink-0 justify-between px-4 py-1.5 text-[13px] text-muted-ink">
			<span>{board.filtering ? `${ids.length.toLocaleString()} of ${(total?.all ?? 0).toLocaleString()}` : hint}</span>
			{#if next && next.id !== status.id}<span>Swipe for {statusLabel(next)}</span>{/if}
		</div>
	{/if}

	<div
		id="phone-column"
		role="tabpanel"
		aria-label={status ? statusLabel(status) : 'Tickets'}
		class="relative min-h-0 flex-1 touch-pan-y"
		onpointerdown={down}
		onpointerup={up}
		onpointercancel={() => (swipe = null)}
		onclickcapture={(e) => swallow && e.stopPropagation()}
	>
		{#if ids.length === 0}
			<p class="px-4 pt-3 text-[14px] text-muted-ink">
				{board.filtering ? 'Nothing here matches the filters.' : 'No tickets in this status.'}
			</p>
		{/if}
		<VirtualList bind:scroller keys={ids} rowHeight={CARD_ROW} pad={COLUMN_PAD} class="absolute inset-0 touch-pan-y px-3">
			{#snippet row(n)}
				<TicketCard {n} phone />
			{/snippet}
		</VirtualList>
	</div>
</div>
