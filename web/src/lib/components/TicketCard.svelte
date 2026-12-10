<script lang="ts">
	import { board, registerCard } from '$lib/store.svelte';
	import { dnd, draggable } from '$lib/dnd.svelte';
	import { fmtId } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';
	import LeaseBar from './LeaseBar.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import LabelChip from './LabelChip.svelte';
	import EpicProgress from './EpicProgress.svelte';
	import ParentChip from './ParentChip.svelte';
	import Link2 from '@lucide/svelte/icons/link-2';
	import Layers from '@lucide/svelte/icons/layers';
	import PencilLine from '@lucide/svelte/icons/pencil-line';
	import { drafts } from '$lib/drafts.svelte';
	import { longpress } from '$lib/longpress';
	import { phoneUi } from '$lib/phone.svelte';

	/** `phone` (T-166): long-press opens "Move to…" instead of drag, which touch can't do. */
	let { n, phone = false }: { n: number; phone?: boolean } = $props();

	function grab(node: HTMLElement, n: number) {
		if (!phone) return draggable(node, n);
		const lp = longpress(node, () => board.canWrite && (phoneUi.move = n));
		return { update() {}, destroy: lp.destroy };
	}

	const t = $derived(board.tickets.get(n));
	const status = $derived(t ? board.statusById.get(t.status_id) : undefined);
	const blocked = $derived(t ? board.blockedBy(t).length : 0);
	const touch = $derived(board.touched.get(n));
	// Epics: progress replaces the labels; containers aren't claimable.
	const pr = $derived(board.progress(n));
	const container = $derived(board.isContainer(n));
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
		use:grab={n}
		role="button"
		tabindex="-1"
		aria-label="{fmtId(n)} {t.title}"
		onclick={() => board.openTicket(n)}
		class="group relative flex h-[108px] cursor-pointer flex-col overflow-hidden rounded-md border-(length:--edge) border-hairline bg-surface pl-3.5 pr-3 pt-2 pb-2.5 shadow-lift transition-[border-color,opacity] select-none hover:border-muted-ink/40 brut:hover:border-hairline active:cursor-grabbing"
		class:!border-signal={board.selected === n}
		class:ring-1={board.selected === n}
		class:ring-signal={board.selected === n}
		class:sel={board.selected === n}
		class:opacity-35={dnd.n === n}
		class:epic={pr !== undefined && board.selected !== n}
		class:opacity-70={status?.category === 'done' || status?.category === 'cancelled'}
		style:-webkit-touch-callout={phone ? 'none' : undefined}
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
			<TicketId {n} />
			{#if board.pending.has(n)}
				<span class="size-1.5 animate-pulse rounded-full bg-signal" title="Saving"></span>
			{/if}
			{#if drafts.has(n)}
				<span class="inline-flex text-signal" title="Unsaved draft" aria-label="Unsaved draft"><PencilLine class="size-3" /></span>
			{/if}
			{#if pr}
				<span class="ml-auto inline-flex items-center gap-1 text-[11.5px]"><Layers class="size-3.5 text-ink" />Epic</span>
			{:else if t.lease && t.parent}
				<ParentChip n={t.parent} short class="ml-auto" />
			{/if}
			{#if blocked}
				<span class="inline-flex {pr || (t.lease && t.parent) ? '' : 'ml-auto'} items-center gap-0.5 text-[11.5px]" title="Blocked by {blocked} open {blocked === 1 ? 'ticket' : 'tickets'}">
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
			{:else if pr}
				<div class="mb-1.5 flex items-center text-[12px] leading-none">
					<span class="tnum font-medium">{pr.done}/{pr.total - pr.cancelled} done</span>
					{#if container}
						<span class="ml-auto text-muted-ink" title="It has open children, so agents can’t claim it">Not claimable</span>
					{/if}
				</div>
				<EpicProgress {pr} />
			{:else}
				<div class="flex items-center gap-1 overflow-hidden text-[11.5px] text-muted-ink">
					{#if t.parent}<ParentChip n={t.parent} class="min-w-0" />{/if}
					{#each chips.slice(0, t.parent ? 1 : 2) as c (c.id)}
						<LabelChip id={c.id} name={c.name} class="truncate" />
					{/each}
					{#if chips.length > (t.parent ? 1 : 2)}<span class="tnum">+{chips.length - (t.parent ? 1 : 2)}</span>{/if}
					{#if t.assignee}
						<span class="ml-auto shrink-0 truncate pl-1" title={t.assignee}>{board.nameOf(t.assignee)}</span>
					{/if}
				</div>
			{/if}
		</div>
	</div>
{/if}

<style>
	/* An epic sits on a second sheet: it holds other tickets. */
	.epic {
		box-shadow:
			3px 3px 0 -1px var(--surface),
			3px 3px 0 0 var(--hairline);
	}
	/* On the default theme the ring is the edge's own black, so the selected card takes the selection wash too. */
	:global(:root:not([data-theme='classic'])) .sel {
		background-color: var(--signal-wash);
	}
</style>
