<!--
	The phone's filter row (T-166): a Filters button with the number of active
	filters, then one removable chip per active filter. It scrolls sideways
	inside itself, never the page.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { phoneUi } from '$lib/phone.svelte';
	import { fmtId } from '$lib/types';
	import SlidersHorizontal from '@lucide/svelte/icons/sliders-horizontal';
	import X from '@lucide/svelte/icons/x';

	type Chip = { key: string; text: string; clear: () => void };
	const chips = $derived.by(() => {
		const out: Chip[] = [];
		const q = board.q.trim();
		if (q) out.push({ key: 'q', text: `“${q}”`, clear: () => (board.q = '') });
		if (board.priorityFilter !== null) out.push({ key: 'p', text: `P${board.priorityFilter}`, clear: () => (board.priorityFilter = null) });
		if (board.assigneeFilter !== null) {
			const a = board.assigneeFilter;
			out.push({
				key: 'a',
				text: a === '' ? 'Unassigned' : a === board.me ? 'Assigned to me' : board.nameOf(a),
				clear: () => (board.assigneeFilter = null)
			});
		}
		if (board.reporterFilter !== null) out.push({ key: 'r', text: 'Reported by me', clear: () => (board.reporterFilter = null) });
		for (const id of board.labelFilter) {
			const name = board.labelById.get(id)?.name;
			if (name) out.push({ key: `l${id}`, text: name, clear: () => board.toggleLabel(id) });
		}
		if (board.epicFilter !== null) out.push({ key: 'e', text: `In ${fmtId(board.epicFilter)}`, clear: () => (board.epicFilter = null) });
		if (board.hideEpics) out.push({ key: 'h', text: 'Epics hidden', clear: () => (board.hideEpics = false) });
		return out;
	});
</script>

<div class="flex shrink-0 gap-2 overflow-x-auto px-4 py-2.5 [scrollbar-width:none]">
	<button
		class="flex h-9 shrink-0 items-center gap-1.5 rounded-full border border-muted-ink/40 bg-surface px-3 text-[14px] font-medium"
		onclick={() => (phoneUi.filters = 'open')}
	>
		<SlidersHorizontal class="size-4" />
		Filters
		{#if chips.length}
			<span class="tnum min-w-[18px] rounded-full bg-signal px-1.5 text-center text-[12px] leading-[18px] text-primary-foreground">{chips.length}</span>
		{/if}
	</button>
	{#each chips as c (c.key)}
		<button
			class="flex h-9 max-w-[220px] shrink-0 items-center gap-1 rounded-full bg-signal-wash pr-2 pl-3 text-[14px] text-signal"
			aria-label="Remove filter {c.text}"
			onclick={c.clear}
		>
			<span class="truncate">{c.text}</span>
			<X class="size-4 shrink-0" />
		</button>
	{/each}
</div>
