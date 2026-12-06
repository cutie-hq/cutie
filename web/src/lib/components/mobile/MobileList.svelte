<!--
	The phone list (T-166): grouped by status, in the desktop list's order and
	sort (board.listRows), dense for scanning many tickets: one 44px line per
	ticket with priority, id, the title (truncated) and who (the lease holder,
	else the assignee). One fixed row height, so the same VirtualList windows
	it; a group row is its header at the same height.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { phoneUi } from '$lib/phone.svelte';
	import { longpress } from '$lib/longpress';
	import { fmtId, statusLabel } from '$lib/types';
	import VirtualList from '../VirtualList.svelte';
	import PriorityGlyph from '../PriorityGlyph.svelte';
	import FilterChips from './FilterChips.svelte';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import Layers from '@lucide/svelte/icons/layers';

	const ROW = 44;
	const rows = $derived(board.listRows);
	const keys = $derived(rows.map((r) => (r.kind === 'group' ? `g${r.status.id}` : `t${r.n}`)));

	function toggle(id: number) {
		if (board.listCollapsed.has(id)) board.listCollapsed.delete(id);
		else board.listCollapsed.add(id);
	}
</script>

<div class="flex h-full flex-col">
	<FilterChips />
	<div class="relative min-h-0 flex-1">
		<VirtualList {keys} rowHeight={ROW} class="absolute inset-0">
			{#snippet row(_k, i)}
				{@const r = rows[i]}
				{#if r.kind === 'group'}
					{@const closed = board.listCollapsed.has(r.status.id)}
					<div class="h-full">
						<button
							onclick={() => toggle(r.status.id)}
							aria-expanded={!closed}
							class="flex h-full w-full items-center gap-2 border-y border-hairline bg-muted/60 px-4 text-left text-[14px] font-semibold"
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
							class="flex h-full w-full cursor-pointer items-center gap-2 border-b border-hairline/70 bg-surface px-4 text-left select-none"
							style:-webkit-touch-callout="none"
						>
							<PriorityGlyph p={t.priority} />
							<span class="tnum w-[68px] shrink-0 truncate text-[12px] text-muted-ink">{fmtId(t.n)}</span>
							{#if pr}<Layers class="size-3.5 shrink-0 text-ink" aria-label="Epic" />{/if}
							<span
								class="min-w-0 flex-1 truncate text-[14px] font-medium"
								class:line-through={st?.category === 'cancelled'}
								class:text-muted-ink={st?.category === 'done' || st?.category === 'cancelled'}>{t.title}</span
							>
							{#if t.lease}
								<span class="max-w-[72px] shrink-0 truncate text-[12px] font-semibold text-signal">{board.nameOf(t.lease.holder)}</span>
							{:else if t.assignee}
								<span class="max-w-[72px] shrink-0 truncate text-[12px] text-muted-ink">{board.nameOf(t.assignee)}</span>
							{/if}
						</div>
					{/if}
				{/if}
			{/snippet}
		</VirtualList>
	</div>
</div>
