<script lang="ts">
	import { untrack } from 'svelte';
	import { board, CARD_ROW, COLUMN_PAD } from '$lib/store.svelte';
	import { dnd, dropzone, type Zone } from '$lib/dnd.svelte';
	import { statusLabel, type Status } from '$lib/types';
	import VirtualList from './VirtualList.svelte';
	import TicketCard from './TicketCard.svelte';
	import ChevronsRightLeft from '@lucide/svelte/icons/chevrons-right-left';

	let { status }: { status: Status } = $props();

	const zoneId = $derived(`col-${status.id}`);
	const ids = $derived(board.columns.get(status.id) ?? []);
	const total = $derived(board.totals.get(status.id));
	const collapsed = $derived(board.collapsed.has(status.id));
	const recency = $derived(status.category === 'done' || status.category === 'cancelled');
	const over = $derived(dnd.target?.zone === zoneId);

	let scroller = $state<HTMLElement | null>(null);
	let list = $state<VirtualList<number> | null>(null);

	const zone: Zone = {
		get id() {
			return zoneId;
		},
		scroller: () => scroller,
		resolve(_x, y, n) {
			if (collapsed || recency || !scroller) return { zone: zoneId, status_id: status.id, y: COLUMN_PAD - 5 };
			const r = scroller.getBoundingClientRect();
			const cur = untrack(() => ids);
			const idx = Math.max(0, Math.min(cur.length, Math.round((y - r.top + scroller.scrollTop - COLUMN_PAD) / CARD_ROW)));
			let a = idx - 1;
			if (cur[a] === n) a--;
			let b = idx;
			if (cur[b] === n) b++;
			const pa = cur[a] !== undefined ? board.tickets.get(cur[a])?.priority : undefined;
			const pb = cur[b] !== undefined ? board.tickets.get(cur[b])?.priority : undefined;
			return { zone: zoneId, status_id: status.id, priority: pa ?? pb, y: COLUMN_PAD + idx * CARD_ROW - 5 };
		}
	};

	// Keep keyboard selection in view.
	$effect(() => {
		const sel = board.selected;
		if (sel === null) return;
		const i = untrack(() => ids.indexOf(sel));
		if (i >= 0) list?.scrollToIndex(i);
	});

	function toggle() {
		if (collapsed) board.collapsed.delete(status.id);
		else board.collapsed.add(status.id);
	}
</script>

{#if collapsed}
	<button
		use:dropzone={zone}
		onclick={toggle}
		class="flex h-full w-11 shrink-0 flex-col items-center gap-3 rounded-lg border border-transparent py-3 text-muted-ink transition-colors hover:bg-surface/60 hover:text-ink"
		class:!border-signal={over}
		class:!bg-signal-wash={over}
		title="Show {statusLabel(status)}"
	>
		<span class="h-3.5 w-[3px] rounded-full" style:background="var(--cat-{status.category})"></span>
		<span class="tnum text-[12px]">{total?.all ?? 0}</span>
		<span class="text-[13px] font-semibold [writing-mode:vertical-rl]">{statusLabel(status)}</span>
	</button>
{:else}
	<section
		class="flex h-full w-[288px] shrink-0 flex-col rounded-lg transition-colors"
		class:bg-signal-wash={over}
		aria-label={statusLabel(status)}
	>
		<header class="flex h-9 shrink-0 items-center gap-2 px-2.5">
			<span class="h-3.5 w-[3px] rounded-full" style:background="var(--cat-{status.category})"></span>
			<h2 class="text-[13px] font-semibold">{statusLabel(status)}</h2>
			<span class="tnum text-[12px] text-muted-ink">
				{board.filtering ? `${ids.length} of ${total?.all ?? 0}` : (total?.all ?? 0).toLocaleString()}
			</span>
			<span class="tnum ml-auto text-[12px] text-muted-ink">
				{#if status.category === 'active' && total?.leased}
					<span class="text-signal">{total.leased} leased</span>
				{:else if status.category === 'todo' && total}
					{total.ready.toLocaleString()} ready
				{/if}
			</span>
			<button onclick={toggle} class="rounded p-1 text-muted-ink hover:bg-surface hover:text-ink" title="Collapse">
				<ChevronsRightLeft class="size-3.5" />
			</button>
		</header>

		<div use:dropzone={zone} class="relative min-h-0 flex-1">
			{#if ids.length === 0}
				<p class="px-3 pt-3 text-[12.5px] text-muted-ink">
					{board.filtering ? 'Nothing here matches the filters.' : 'No tickets. Drag one here to move it.'}
				</p>
			{/if}
			<VirtualList
				bind:this={list}
				bind:scroller
				keys={ids}
				rowHeight={CARD_ROW}
				pad={COLUMN_PAD}
				class="absolute inset-0 px-2"
			>
				{#snippet row(n)}
					<TicketCard {n} />
				{/snippet}
				{#snippet after()}
					{#if over && dnd.target}
						<div class="pointer-events-none absolute inset-x-1 z-10 flex items-center" style:top="{dnd.target.y}px">
							<span class="h-0.5 flex-1 rounded-full bg-signal"></span>
							{#if dnd.target.priority !== undefined}
								<span class="tnum ml-1 rounded bg-signal px-1 text-[11px] font-semibold text-white">P{dnd.target.priority}</span>
							{/if}
						</div>
					{/if}
				{/snippet}
			</VirtualList>
		</div>
	</section>
{/if}
