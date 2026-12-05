<!--
	The phone list (T-166): grouped by status, in the desktop list's order and
	sort (board.listRows). Each row: priority, id, parent and who (the lease
	holder, else the assignee) on top, the title on its own line below. One
	fixed row height, so the same VirtualList windows it; a group row is a
	gap and its header.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { phoneUi } from '$lib/phone.svelte';
	import { longpress } from '$lib/longpress';
	import { fmtId, statusLabel } from '$lib/types';
	import VirtualList from '../VirtualList.svelte';
	import PriorityGlyph from '../PriorityGlyph.svelte';
	import ParentChip from '../ParentChip.svelte';
	import FilterChips from './FilterChips.svelte';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import Layers from '@lucide/svelte/icons/layers';

	const ROW = 78;
	const rows = $derived(board.listRows);
	const keys = $derived(rows.map((r) => (r.kind === 'group' ? `g${r.status.id}` : `t${r.n}`)));
	const matching = $derived(rows.reduce((c, r) => (r.kind === 'group' ? c + r.count : c), 0));
	const sortName = $derived({ priority: 'by priority', updated: 'by last update', id: 'newest first' }[board.listSort]);

	function toggle(id: number) {
		if (board.listCollapsed.has(id)) board.listCollapsed.delete(id);
		else board.listCollapsed.add(id);
	}
</script>

<div class="flex h-full flex-col">
	<div class="flex h-11 shrink-0 items-center border-b border-hairline px-4 text-[15px] font-semibold">
		{board.filtering ? 'Matching tickets' : 'All tickets'}
		<span class="tnum ml-2 text-[13px] font-normal text-muted-ink">{matching.toLocaleString()}</span>
		<span class="flex-1"></span>
		<button class="text-[14px] font-normal text-muted-ink" onclick={() => (phoneUi.filters = 'open')}>{sortName}</button>
	</div>
	<FilterChips />
	<div class="relative min-h-0 flex-1">
		<VirtualList {keys} rowHeight={ROW} class="absolute inset-0">
			{#snippet row(_k, i)}
				{@const r = rows[i]}
				{#if r.kind === 'group'}
					{@const closed = board.listCollapsed.has(r.status.id)}
					<div class="flex h-full flex-col justify-end">
						<button
							onclick={() => toggle(r.status.id)}
							aria-expanded={!closed}
							class="flex h-10 w-full items-center gap-2 border-y border-hairline bg-muted/60 px-4 text-left text-[14px] font-semibold"
						>
							<ChevronDown class="size-3.5 text-muted-ink transition-transform {closed ? '-rotate-90' : ''}" />
							<span class="h-[13px] w-[3px] rounded-full" style:background="var(--cat-{r.status.category})"></span>
							{statusLabel(r.status)}
							<span class="tnum font-normal text-muted-ink">{r.count.toLocaleString()}</span>
						</button>
					</div>
				{:else}
					{@const t = board.tickets.get(r.n)}
					{#if t}
						{@const st = board.statusById.get(t.status_id)}
						{@const pr = board.progress(t.n)}
						<div
							use:longpress={board.canWrite ? () => (phoneUi.move = t.n) : null}
							role="button"
							tabindex="0"
							onclick={() => board.openTicket(t.n)}
							onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), board.openTicket(t.n))}
							aria-label="{fmtId(t.n)} {t.title}"
							class="flex h-full w-full cursor-pointer flex-col gap-0.5 border-b border-hairline/70 bg-surface px-4 py-[9px] text-left select-none"
							style:-webkit-touch-callout="none"
						>
							<span class="flex w-full items-center gap-[7px] text-[13px] text-muted-ink">
								<PriorityGlyph p={t.priority} />
								<span class="tnum">{fmtId(t.n)}</span>
								{#if pr}<Layers class="size-3.5 text-ink" aria-label="Epic" />{/if}
								{#if t.parent}<ParentChip n={t.parent} short />{/if}
								<span class="flex-1"></span>
								{#if t.lease}
									<span class="truncate font-semibold text-signal">{board.nameOf(t.lease.holder)}</span>
								{:else if t.assignee}
									<span class="truncate">{board.nameOf(t.assignee)}</span>
								{/if}
							</span>
							<span
								class="line-clamp-2 text-[15px] leading-[1.3] font-medium"
								class:line-through={st?.category === 'cancelled'}
								class:text-muted-ink={st?.category === 'done' || st?.category === 'cancelled'}>{t.title}</span
							>
						</div>
					{/if}
				{/if}
			{/snippet}
		</VirtualList>
	</div>
</div>
