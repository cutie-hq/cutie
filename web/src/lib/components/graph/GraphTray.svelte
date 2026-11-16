<script lang="ts">
	// An open epic: a recessed tray, one step deeper per level, holding its
	// tickets. The header carries derived progress, never a status of its own.
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';
	import EpicProgress from '../EpicProgress.svelte';
	import Layers from '@lucide/svelte/icons/layers';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import type { LBox } from '$lib/graph/layout';

	let {
		b,
		lit,
		onhover,
		ontoggle
	}: { b: LBox; lit: boolean; onhover: (n: number | null) => void; ontoggle: (n: number) => void } = $props();

	const t = $derived(board.tickets.get(b.n));
	const pr = $derived(board.progress(b.n));
</script>

<div
	class="tray absolute top-0 left-0"
	class:lit
	class:sel={board.selected === b.n}
	style:--depth={b.depth}
	style:transform="translate({b.x}px, {b.y}px)"
	style:width="{b.w}px"
	style:height="{b.h}px"
>
	{#each b.dividers as x, i (i)}
		<span class="divider" style:left="{x - b.x}px" aria-hidden="true"></span>
	{/each}
	<div class="flex h-10 items-center gap-1.5 pr-3 pl-1.5">
		<button
			type="button"
			class="flex size-6 shrink-0 items-center justify-center rounded text-muted-ink hover:bg-surface hover:text-ink"
			onpointerdown={(e) => e.stopPropagation()}
			onclick={(e) => (e.stopPropagation(), ontoggle(b.n))}
			aria-label="Close {fmtId(b.n)}"
			aria-expanded="true"
			title="Collapse to one card"
		>
			<ChevronDown class="size-4" />
		</button>
		<button
			type="button"
			class="flex min-w-0 items-center gap-1.5 rounded px-1 py-0.5 hover:bg-surface"
			onpointerdown={(e) => e.stopPropagation()}
			onclick={(e) => (e.stopPropagation(), board.openTicket(b.n))}
			onpointerenter={() => onhover(b.n)}
			onpointerleave={() => onhover(null)}
		>
			<Layers class="size-3.5 shrink-0" />
			<TicketId n={b.n} class="shrink-0 text-[12px] text-muted-ink" />
			<span class="truncate text-[13px] font-semibold">{t?.title}</span>
		</button>
		{#if pr}
			<span class="ml-auto flex shrink-0 items-center gap-2 pl-2">
				<span class="tnum text-[12px] text-muted-ink" title="{pr.done} of {pr.total - pr.cancelled} done">{pr.done}/{pr.total - pr.cancelled}</span>
				<span class="w-12"><EpicProgress {pr} /></span>
			</span>
		{/if}
	</div>
</div>

<style>
	.tray {
		border: 1px solid var(--hairline);
		border-radius: calc(12px - min(var(--depth), 3) * 2px);
		background: color-mix(in srgb, var(--ink) calc(4% + min(var(--depth), 3) * 3%), var(--ground));
	}
	.tray.lit,
	.tray.sel {
		border-color: var(--signal);
	}
	.divider {
		position: absolute;
		top: 40px;
		bottom: 10px;
		width: 0;
		border-left: 1px dashed color-mix(in srgb, var(--muted-ink) 22%, transparent);
	}
</style>
