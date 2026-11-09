<script lang="ts">
	import { board, registerCard } from '$lib/store.svelte';
	import { dnd, draggable } from '$lib/dnd.svelte';
	import { fmtId } from '$lib/types';
	import LeaseBar from './LeaseBar.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import LabelChip from './LabelChip.svelte';
	import Link2 from '@lucide/svelte/icons/link-2';

	let { n }: { n: number } = $props();

	const t = $derived(board.tickets.get(n));
	const status = $derived(t ? board.statusById.get(t.status_id) : undefined);
	const blocked = $derived(t ? board.blockedBy(t).length : 0);
	const touch = $derived(board.touched.get(n));
	const chips = $derived(
		(t?.labels ?? []).flatMap((id) => {
			const name = board.labelById.get(id)?.name;
			return name ? [{ id, name }] : [];
		})
	);
</script>

{#if t}
	<!-- svelte-ignore a11y_click_events_have_key_events -->
	<div
		use:registerCard={n}
		use:draggable={n}
		role="button"
		tabindex="-1"
		aria-label="{fmtId(n)} {t.title}"
		onclick={() => board.openTicket(n)}
		class="group relative flex h-[108px] cursor-pointer flex-col overflow-hidden rounded-md border border-hairline bg-surface pl-3.5 pr-3 pt-2 pb-2.5 transition-[border-color,opacity] select-none hover:border-muted-ink/40 active:cursor-grabbing"
		class:!border-signal={board.selected === n}
		class:ring-1={board.selected === n}
		class:ring-signal={board.selected === n}
		class:opacity-35={dnd.n === n}
		class:opacity-70={status?.category === 'done' || status?.category === 'cancelled'}
	>
		{#key touch}
			<div class="pointer-events-none absolute inset-0" class:agent-touch={touch !== undefined}></div>
		{/key}
		<span
			class="absolute inset-y-0 left-0 w-[3px]"
			style:background="var(--cat-{status?.category ?? 'todo'})"
			aria-hidden="true"
		></span>

		<div class="relative flex items-center gap-1.5 text-[12px] text-muted-ink">
			<PriorityGlyph p={t.priority} />
			<span class="tnum">{fmtId(n)}</span>
			{#if board.pending.has(n)}
				<span class="size-1.5 animate-pulse rounded-full bg-signal" title="Saving"></span>
			{/if}
			{#if blocked}
				<span class="ml-auto inline-flex items-center gap-0.5 text-[11.5px]" title="Blocked by {blocked} open {blocked === 1 ? 'ticket' : 'tickets'}">
					<Link2 class="size-3" />
					<span class="tnum">{blocked}</span>
				</span>
			{/if}
		</div>

		<p class="relative mt-1 line-clamp-2 text-[14px] leading-[1.3] font-medium text-ink" class:line-through={status?.category === 'cancelled'}>
			{t.title}
		</p>

		<div class="relative mt-auto">
			{#if t.lease}
				<LeaseBar {n} lease={t.lease} />
			{:else}
				<div class="flex items-center gap-1 overflow-hidden text-[11.5px] text-muted-ink">
					{#each chips.slice(0, 2) as c (c.id)}
						<LabelChip id={c.id} name={c.name} class="truncate" />
					{/each}
					{#if chips.length > 2}<span class="tnum">+{chips.length - 2}</span>{/if}
					{#if t.assignee}
						<span class="ml-auto shrink-0 truncate pl-1">{t.assignee}</span>
					{/if}
				</div>
			{/if}
		</div>
	</div>
{/if}
