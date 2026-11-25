<script lang="ts">
	import { untrack } from 'svelte';
	import { board, LIST_ROW, registerCard, type ListSort } from '$lib/store.svelte';
	import { dnd, draggable, dropzone, type Zone } from '$lib/dnd.svelte';
	import { statusLabel } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';
	import { ago } from '$lib/utils';
	import VirtualList from './VirtualList.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import LabelChip from './LabelChip.svelte';
	import ParentChip from './ParentChip.svelte';
	import Layers from '@lucide/svelte/icons/layers';
	import PencilLine from '@lucide/svelte/icons/pencil-line';
	import { drafts } from '$lib/drafts.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import Link2 from '@lucide/svelte/icons/link-2';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';

	const COLS = '22px 76px minmax(260px,1fr) 128px 150px 210px 48px 64px';
	let scroller = $state<HTMLElement | null>(null);
	let list = $state<VirtualList<string> | null>(null);

	const rows = $derived(board.listRows);
	const keys = $derived(rows.map((r) => (r.kind === 'group' ? `g${r.status.id}` : `t${r.n}`)));

	const zone: Zone = {
		id: 'list',
		scroller: () => scroller,
		resolve(_x, y) {
			if (!scroller) return null;
			const rs = untrack(() => rows);
			const r = scroller.getBoundingClientRect();
			const under = Math.max(0, Math.min(rs.length - 1, Math.floor((y - r.top + scroller.scrollTop - 32) / LIST_ROW)));
			// The group a row belongs to is the nearest header above it.
			let g = under;
			while (g > 0 && rs[g].kind !== 'group') g--;
			const head = rs[g];
			if (head?.kind !== 'group') return null;
			let end = g + 1;
			while (end < rs.length && rs[end].kind !== 'group') end++;
			return { zone: 'list', status_id: head.status.id, band: { y: g * LIST_ROW, h: (end - g) * LIST_ROW } };
		}
	};

	$effect(() => {
		const sel = board.selected;
		if (sel === null) return;
		const i = untrack(() => keys.indexOf(`t${sel}`));
		if (i >= 0) list?.scrollToIndex(i);
	});

	function toggle(id: number) {
		if (board.listCollapsed.has(id)) board.listCollapsed.delete(id);
		else board.listCollapsed.add(id);
	}

	const sorts: { key: ListSort; label: string }[] = [
		{ key: 'priority', label: 'Priority' },
		{ key: 'updated', label: 'Updated' },
		{ key: 'id', label: 'Newest' }
	];
</script>

<div class="flex h-full flex-col px-3 pt-2 pb-3">
	<div class="flex items-center gap-1 pb-2 pl-1 text-[12.5px] text-muted-ink">
		<span class="mr-1">Sort within status by</span>
		{#each sorts as s (s.key)}
			<button
				onclick={() => (board.listSort = s.key)}
				class="inline-flex items-center gap-1 rounded px-2 py-0.5 hover:bg-surface hover:text-ink"
				class:!bg-surface={board.listSort === s.key}
				class:!text-ink={board.listSort === s.key}
				class:font-medium={board.listSort === s.key}
			>
				{s.label}
				{#if board.listSort === s.key}<ArrowDown class="size-3" />{/if}
			</button>
		{/each}
	</div>

	<div class="min-h-0 flex-1 overflow-x-auto rounded-lg border border-hairline bg-surface">
		<div class="relative h-full min-w-[960px]">
			<div use:dropzone={zone} class="absolute inset-0">
				<VirtualList bind:this={list} bind:scroller {keys} rowHeight={LIST_ROW} headerHeight={32} class="absolute inset-0">
					{#snippet header()}
						<div
							class="grid h-8 items-center gap-3 border-b border-hairline bg-surface px-3 text-[12px] font-medium text-muted-ink"
							style:grid-template-columns={COLS}
						>
							<span></span><span>Ticket</span><span>Title</span><span>Status</span><span>Assignee or lease</span><span>Labels</span>
							<span title="Open dependencies">Deps</span><span class="text-right">Updated</span>
						</div>
					{/snippet}
					{#snippet row(_k, i)}
						{@const r = rows[i]}
						{#if r.kind === 'group'}
							<button
								onclick={() => toggle(r.status.id)}
								class="flex h-full w-full items-center gap-2 border-b border-hairline bg-ground/60 px-3 text-left text-[13px] font-semibold hover:bg-ground"
							>
								<ChevronRight class="size-3.5 text-muted-ink transition-transform {board.listCollapsed.has(r.status.id) ? '' : 'rotate-90'}" />
								<span class="h-3.5 w-[3px] rounded-full" style:background="var(--cat-{r.status.category})"></span>
								{statusLabel(r.status)}
								<span class="tnum font-normal text-muted-ink">{r.count.toLocaleString()}</span>
							</button>
						{:else}
							{@const t = board.tickets.get(r.n)}
							{#if t}
								{@const st = board.statusById.get(t.status_id)}
								{@const blocked = board.blockedBy(t).length}
								{@const pr = board.progress(t.n)}
								<!-- svelte-ignore a11y_click_events_have_key_events -->
								<div
									use:registerCard={t.n}
									use:draggable={t.n}
									role="button"
									tabindex="-1"
									onclick={() => board.openTicket(t.n)}
									class="grid h-full cursor-pointer items-center gap-3 border-b border-hairline/70 bg-surface px-3 text-[13px] select-none hover:bg-accent/60"
									class:!bg-signal-wash={board.selected === t.n}
									class:opacity-35={dnd.n === t.n}
									style:grid-template-columns={COLS}
								>
									<PriorityGlyph p={t.priority} />
									<TicketId n={t.n} class="text-muted-ink" />
									<span class="flex min-w-0 items-center gap-1.5">
										{#if pr}<Layers class="size-3.5 shrink-0" aria-label="Epic" />{/if}
										<span class="truncate font-medium" class:line-through={st?.category === 'cancelled'}>{t.title}</span>
										{#if pr}<span class="tnum shrink-0 text-[12px] text-muted-ink">{pr.done}/{pr.total - pr.cancelled} done</span>{/if}
										{#if t.parent}<ParentChip n={t.parent} short />{/if}
										{#if board.pending.has(t.n)}<span class="size-1.5 shrink-0 animate-pulse rounded-full bg-signal"></span>{/if}
										{#if drafts.has(t.n)}<span class="inline-flex shrink-0 text-signal" title="Unsaved draft" aria-label="Unsaved draft"><PencilLine class="size-3" /></span>{/if}
									</span>
									<span class="flex items-center gap-1.5 truncate">
										<span class="size-2 shrink-0 rounded-full" style:background="var(--cat-{st?.category})"></span>
										{st ? statusLabel(st) : ''}
									</span>
									<span class="truncate">
										{#if t.lease}
											<span class="font-medium text-signal" title={t.lease.holder}>{board.nameOf(t.lease.holder)}</span>
										{:else}
											<span class="text-muted-ink" title={t.assignee}>{t.assignee ? board.nameOf(t.assignee) : ''}</span>
										{/if}
									</span>
									<span class="flex gap-1 overflow-hidden text-[11.5px] text-muted-ink">
										{#each t.labels ?? [] as id (id)}
											{@const name = board.labelById.get(id)?.name}
											{#if name}<LabelChip {id} {name} class="shrink-0" />{/if}
										{/each}
									</span>
									<span class="tnum inline-flex items-center gap-0.5 text-[12px] text-muted-ink">
										{#if blocked}<Link2 class="size-3" />{blocked}{/if}
									</span>
									<span class="tnum text-right text-[12px] text-muted-ink">{ago(t.updated_at, board.now)}</span>
								</div>
							{/if}
						{/if}
					{/snippet}
					{#snippet after()}
						{#if dnd.target?.zone === 'list' && dnd.target.band && dnd.n !== null && board.tickets.get(dnd.n)?.status_id !== dnd.target.status_id}
							<div
								class="pointer-events-none absolute inset-x-0 z-10 rounded-sm bg-signal-wash/60 ring-2 ring-inset ring-signal"
								style:top="{dnd.target.band.y}px"
								style:height="{dnd.target.band.h}px"
							></div>
						{/if}
					{/snippet}
				</VirtualList>
			</div>
		</div>
	</div>
</div>
