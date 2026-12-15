<!--
	The phone's filter chips (T-166): one removable chip per active filter,
	shown only while a filter is on. The Filters button lives in the top bar.
	The row scrolls sideways inside itself, never the page.
-->
<script lang="ts" module>
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';

	type Chip = { key: string; text: string; clear: () => void };

	/** The active filters, one chip each; the top bar's Filters badge counts them. */
	export function activeFilters(): Chip[] {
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
		if (board.reporterFilter !== null) out.push({ key: 'r', text: board.reporterLabel, clear: () => (board.reporterFilter = null) });
		for (const id of board.labelFilter) {
			const name = board.labelById.get(id)?.name;
			if (name) out.push({ key: `l${id}`, text: name, clear: () => board.toggleLabel(id) });
		}
		if (board.epicFilter !== null) out.push({ key: 'e', text: `In ${fmtId(board.epicFilter)}`, clear: () => (board.epicFilter = null) });
		if (board.hideEpics) out.push({ key: 'h', text: 'Epics hidden', clear: () => (board.hideEpics = false) });
		return out;
	}
</script>

<script lang="ts">
	import X from '@lucide/svelte/icons/x';

	const chips = $derived(activeFilters());
</script>

{#if chips.length}
<div class="flex shrink-0 gap-2 overflow-x-auto px-4 py-2 [scrollbar-width:none]">
	{#each chips as c (c.key)}
		<button
			class="flex h-9 max-w-[220px] shrink-0 items-center gap-1 rounded-full brut:rounded-none bg-signal-wash pr-2 pl-3 text-[14px] text-signal"
			aria-label="Remove filter {c.text}"
			onclick={c.clear}
		>
			<span class="truncate">{c.text}</span>
			<X class="size-4 shrink-0" />
		</button>
	{/each}
</div>
{/if}
