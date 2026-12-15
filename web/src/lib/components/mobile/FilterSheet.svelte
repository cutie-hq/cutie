<!--
	The phone's Filters sheet (T-166). It edits the same store filters the
	desktop FilterBar does, with the same meaning: one priority, one person,
	any number of labels, one epic.
-->
<script lang="ts">
	import { page } from '$app/state';
	import { board, type ListSort } from '$lib/store.svelte';
	import { phoneUi } from '$lib/phone.svelte';
	import { epicTree } from '$lib/epics';
	import { fmtId } from '$lib/types';
	import BottomSheet from './BottomSheet.svelte';
	import PriorityGlyph from '../PriorityGlyph.svelte';
	import Search from '@lucide/svelte/icons/search';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import Check from '@lucide/svelte/icons/check';
	import Link from '@lucide/svelte/icons/link';

	const open = $derived(phoneUi.filters !== false);
	const onList = $derived(page.url.pathname === '/list');
	let epicsOpen = $state(false);
	let epicQuery = $state('');

	const epics = $derived.by(() => (open && epicsOpen ? epicTree() : []));
	const shownEpics = $derived.by(() => {
		const q = epicQuery.trim().toLowerCase();
		if (!q) return epics;
		return epics.filter((e) => `${fmtId(e.n)} ${board.tickets.get(e.n)?.title ?? ''}`.toLowerCase().includes(q));
	});
	const count = $derived.by(() => {
		let c = 0;
		for (const ids of board.columns.values()) c += ids.length;
		return c;
	});

	const sorts: { key: ListSort; label: string }[] = [
		{ key: 'priority', label: 'Priority' },
		{ key: 'updated', label: 'Updated' },
		{ key: 'id', label: 'Newest' }
	];

	const chip =
		'h-9 rounded-full brut:rounded-none border px-3 text-[14px] border-hairline bg-surface text-ink aria-pressed:border-ink aria-pressed:bg-ink aria-pressed:text-surface';
	const people = $derived.by(() => {
		const out: { v: string; label: string }[] = [{ v: '', label: 'Unassigned' }];
		if (board.me) out.push({ v: board.me, label: 'Me' });
		for (const a of board.assignees) if (a !== board.me) out.push({ v: a, label: board.nameOf(a) });
		return out;
	});
</script>

<BottomSheet
	open={open}
	onclose={() => (phoneUi.filters = false)}
	label="Filters"
	title="Filters"
	class="h-[calc(100dvh-48px)]"
>
	{#snippet footer()}
		<div class="flex gap-2.5">
			<button
				class="h-[50px] rounded-xl border border-hairline bg-surface px-[18px] text-[16px] font-medium disabled:text-muted-ink"
				disabled={!board.filtering}
				onclick={() => board.clearFilters()}>Clear</button
			>
			<button
				class="grid h-[50px] w-[50px] shrink-0 place-items-center rounded-xl border border-hairline bg-surface"
				aria-label="Copy link"
				title="Copy a link to this view's filters"
				onclick={(e) => board.copyShareLink(page.url.pathname, e.currentTarget)}><Link class="size-5" /></button
			>
			<button class="h-[50px] flex-1 rounded-xl bg-primary text-[16px] font-semibold text-primary-foreground" onclick={() => (phoneUi.filters = false)}>
				Show {count.toLocaleString()}
				{count === 1 ? 'ticket' : 'tickets'}
			</button>
		</div>
	{/snippet}

	<div class="flex flex-col gap-[18px] pt-4">
		<label class="flex h-[46px] items-center gap-2 rounded-[10px] border border-hairline px-3 focus-within:border-signal">
			<Search class="size-[18px] text-muted-ink" />
			<input
				bind:value={board.q}
				type="search"
				enterkeyhint="search"
				aria-label="Search title, body or ID"
				placeholder="Search title, body or ID"
				class="min-w-0 flex-1 bg-transparent text-[16px] outline-none placeholder:text-muted-ink"
			/>
		</label>
		<span role="status" class="-mt-3 text-[13px] text-muted-ink empty:hidden">{board.searchTooBroad !== null ? 'Too many matches — keep typing' : ''}</span>

		<section>
			<h3 class="mb-2 text-[15px] font-semibold">Priority</h3>
			<div class="grid grid-cols-4 gap-2">
				{#each [0, 1, 2, 3] as p (p)}
					<button
						class="flex h-11 items-center justify-center gap-1.5 rounded-[10px] border border-hairline bg-surface text-[15px] font-semibold aria-pressed:border-ink aria-pressed:bg-ink aria-pressed:text-surface"
						aria-pressed={board.priorityFilter === p}
						onclick={() => (board.priorityFilter = board.priorityFilter === p ? null : p)}
					>
						<PriorityGlyph {p} />P{p}
					</button>
				{/each}
			</div>
		</section>

		<section>
			<h3 class="mb-2 text-[15px] font-semibold">People and agents</h3>
			<div class="flex flex-wrap gap-2">
				{#each people as p (p.v)}
					<button
						class={chip}
						aria-pressed={board.assigneeFilter === p.v}
						onclick={() => (board.assigneeFilter = board.assigneeFilter === p.v ? null : p.v)}
					>
						{p.label}
					</button>
				{/each}
			</div>
		</section>

		{#if board.labels.length}
			<section>
				<h3 class="mb-2 text-[15px] font-semibold">Labels</h3>
				<div class="flex flex-wrap gap-2">
					{#each board.labels as l (l.id)}
						<button class={chip} aria-pressed={board.labelFilter.includes(l.id)} onclick={() => board.toggleLabel(l.id)}>{l.name}</button>
					{/each}
				</div>
			</section>
		{/if}

		<div class="flex flex-col">
			<button
				class="flex h-[50px] items-center gap-2 border-t border-hairline text-[16px]"
				aria-expanded={epicsOpen}
				onclick={() => (epicsOpen = !epicsOpen)}
			>
				<span class="flex-1 text-left">Epic</span>
				<span class="max-w-[60%] truncate text-muted-ink">
					{board.epicFilter !== null ? `${fmtId(board.epicFilter)} ${board.tickets.get(board.epicFilter)?.title ?? ''}` : 'Any'}
				</span>
				<ChevronDown class="size-4 shrink-0 text-muted-ink transition-transform {epicsOpen ? 'rotate-180' : ''}" />
			</button>
			{#if epicsOpen}
				<div class="mb-2 flex flex-col">
					<input
						bind:value={epicQuery}
						type="search"
						aria-label="Find an epic"
						placeholder="Find an epic"
						class="mb-1 h-10 rounded-[10px] border border-hairline bg-transparent px-3 text-[16px] outline-none focus:border-signal"
					/>
					<button class="flex h-11 items-center gap-2 text-left text-[15px]" onclick={() => (board.epicFilter = null)}>
						<Check class="size-4 {board.epicFilter === null ? '' : 'invisible'}" />Any epic
					</button>
					<button class="flex h-11 items-center gap-2 text-left text-[15px]" aria-pressed={board.hideEpics} onclick={() => (board.hideEpics = !board.hideEpics)}>
						<Check class="size-4 {board.hideEpics ? '' : 'invisible'}" />Hide the epics themselves
					</button>
					{#each shownEpics.slice(0, 200) as e (e.n)}
						<button
							class="flex min-h-11 items-center gap-2 text-left text-[15px]"
							onclick={() => (board.epicFilter = board.epicFilter === e.n ? null : e.n)}
						>
							<Check class="size-4 shrink-0 {board.epicFilter === e.n ? '' : 'invisible'}" />
							<span class="flex min-w-0 items-center gap-1.5" style:padding-left="{e.depth * 14}px">
								<span class="shrink-0 text-[13px] text-muted-ink">{fmtId(e.n)}</span>
								<span class="truncate">{board.tickets.get(e.n)?.title}</span>
							</span>
						</button>
					{:else}
						<p class="py-2 text-[14px] text-muted-ink">No epic matches.</p>
					{/each}
				</div>
			{/if}
			{#if board.me}
				<button
					class="flex h-[50px] items-center border-t border-hairline text-[16px]"
					role="switch"
					aria-checked={board.reporterFilter !== null}
					onclick={() => (board.reporterFilter = board.reporterFilter === null ? board.me : null)}
				>
					<span class="flex-1 text-left">{board.reporterLabel}</span>
					<span class="relative h-[26px] w-11 rounded-full transition-colors {board.reporterFilter !== null ? 'bg-signal' : 'bg-hairline'}">
						<span class="absolute top-[3px] size-5 rounded-full bg-white shadow transition-[left] {board.reporterFilter !== null ? 'left-[21px]' : 'left-[3px]'}"></span>
					</span>
				</button>
			{/if}
			{#if onList}
				<div class="flex h-[50px] items-center gap-3 border-t border-hairline text-[16px]">
					<span class="flex-1">Sort within status</span>
					<div class="inline-flex rounded-[10px] bg-muted p-[3px] brut:p-0" role="group" aria-label="Sort">
						{#each sorts as s (s.key)}
							<button
								class="h-9 rounded-lg px-2.5 text-[14px] aria-pressed:bg-surface aria-pressed:font-semibold aria-pressed:shadow-sm"
								aria-pressed={board.listSort === s.key}
								onclick={() => (board.listSort = s.key)}>{s.label}</button
							>
						{/each}
					</div>
				</div>
			{/if}
		</div>
	</div>
</BottomSheet>
