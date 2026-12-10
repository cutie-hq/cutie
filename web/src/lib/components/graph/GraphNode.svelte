<script lang="ts">
	// One ticket on the graph, or a collapsed epic (drawn on a second sheet).
	import { board } from '$lib/store.svelte';
	import { fmtId, statusLabel } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';
	import PriorityGlyph from '../PriorityGlyph.svelte';
	import EpicProgress from '../EpicProgress.svelte';
	import Layers from '@lucide/svelte/icons/layers';
	import Link2 from '@lucide/svelte/icons/link-2';
	import Check from '@lucide/svelte/icons/check';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import type { LNode } from '$lib/graph/layout';

	let {
		r,
		stub = false,
		trace,
		dim,
		onhover,
		ontoggle
	}: {
		r: LNode;
		/** Another project's ticket, drawn so a dependency across projects stays visible. */
		stub?: boolean;
		trace: 'up' | 'down' | 'self' | null;
		dim: boolean;
		onhover: (n: number | null) => void;
		ontoggle: (n: number) => void;
	} = $props();

	const t = $derived(board.tickets.get(r.n));
	const status = $derived(t ? board.statusById.get(t.status_id) : undefined);
	const cat = $derived(status?.category ?? 'todo');
	const blocked = $derived(t ? board.blockedBy(t).length : 0);
	const ready = $derived(t ? board.isReady(t) : false);
	const pr = $derived(r.kind === 'epic' ? board.progress(r.n) : undefined);
	const touch = $derived(board.touched.get(r.n));
	const leaseAt = $derived(t?.lease ? board.leaseStart(t.lease) : 0);
	const leaseD = $derived(t?.lease ? Date.parse(t.lease.expires_at) - leaseAt : 0);
	const project = $derived(stub && t ? board.projectById.get(t.project) : undefined);
</script>

{#if t}
	<button
		type="button"
		class="node absolute top-0 left-0 text-left"
		class:epic={r.kind === 'epic'}
		class:stub
		class:blocked={blocked > 0}
		class:closed={cat === 'done' || cat === 'cancelled'}
		class:dim
		class:sel={board.selected === r.n}
		data-trace={trace}
		data-n={r.n}
		style:transform="translate({r.x}px, {r.y}px)"
		style:width="{r.w}px"
		style:height="{r.h}px"
		aria-label="{fmtId(r.n)} {t.title}{stub ? ` (in ${project?.name ?? 'another project'})` : ''}"
		title={stub ? `In ${project?.name ?? 'another project'}` : undefined}
		onclick={(e) => (e.stopPropagation(), board.openTicket(r.n))}
		onpointerenter={() => onhover(r.n)}
		onpointerleave={() => onhover(null)}
		onpointerdown={(e) => e.stopPropagation()}
	>
		{#if r.kind === 'epic'}
			<span class="sheet" style:--o="6px" aria-hidden="true"></span>
			<span class="sheet" style:--o="3px" aria-hidden="true"></span>
		{/if}
		<span class="face">
			{#key touch}
				<span class="pointer-events-none absolute inset-0 rounded-[inherit]" class:agent-touch={touch !== undefined}></span>
			{/key}
			<span class="absolute inset-y-0 left-0 w-[3px] rounded-l-[inherit]" style:background="var(--cat-{cat})" aria-hidden="true"></span>

			<span class="relative flex items-center gap-1.5 text-[12px] leading-4 text-muted-ink">
				{#if r.kind === 'epic'}<Layers class="size-3.5 shrink-0 text-ink" />{:else}<PriorityGlyph p={t.priority} />{/if}
				<TicketId n={r.n} />
				<span class="ml-auto flex min-w-0 items-center gap-1 text-[11.5px]">
					{#if stub}
						<span class="truncate">{project?.name ?? ''}</span>
					{:else if t.lease}
						<span class="truncate font-medium text-signal" title={t.lease.holder}>{board.nameOf(t.lease.holder)}</span>
					{:else if pr}
						<span class="tnum text-ink">{pr.done}/{pr.total - pr.cancelled}</span>
					{:else if ready}
						<span class="font-semibold text-ink">Ready</span>
					{:else if blocked}
						<span class="inline-flex items-center gap-0.5" title="Waiting on {blocked} open {blocked === 1 ? 'ticket' : 'tickets'}">
							<Link2 class="size-3" /><span class="tnum">{blocked}</span>
						</span>
					{:else if cat === 'done'}
						<Check class="size-3.5 text-[var(--cat-done)]" />
					{:else if status}
						<span class="truncate">{statusLabel(status)}</span>
					{/if}
				</span>
			</span>

			<span class="relative mt-1 line-clamp-2 text-[13px] leading-[1.3] font-medium text-ink" class:line-through={cat === 'cancelled'}>
				{t.title}
			</span>

			{#if t.lease}
				<span class="absolute right-0 bottom-0 left-[3px] h-[3px] overflow-hidden bg-muted">
					{#key t.lease.expires_at}
						<span class="lease-bar absolute inset-0 bg-signal" style:--d="{leaseD}ms" style:--o="{leaseAt - Date.now()}ms">
							<span class="lease-late absolute inset-0 bg-expiring" style:--d="{leaseD}ms" style:--o="{leaseAt - Date.now()}ms"></span>
						</span>
					{/key}
				</span>
			{:else if pr}
				<span class="absolute inset-x-3 bottom-2"><EpicProgress {pr} /></span>
			{/if}
		</span>
	</button>
	{#if r.kids}
		<button
			type="button"
			class="expand absolute top-0 left-0 flex size-6 items-center justify-center rounded-full border border-hairline bg-surface text-muted-ink hover:text-ink"
			style:transform="translate({r.x + r.w - 8}px, {r.y - 10}px)"
			onpointerdown={(e) => e.stopPropagation()}
			onclick={(e) => (e.stopPropagation(), ontoggle(r.n))}
			aria-label="Open {fmtId(r.n)}"
			aria-expanded="false"
			title="Show its tickets"
		>
			<ChevronRight class="size-3.5" />
		</button>
	{/if}
{/if}

<style>
	.node {
		transition: opacity 160ms ease;
		outline: none;
	}
	.face {
		position: absolute;
		inset: 0;
		display: flex;
		flex-direction: column;
		overflow: hidden;
		border: var(--edge) solid var(--hairline);
		border-radius: 6px;
		background: var(--surface);
		box-shadow: var(--lift);
		padding: 7px 10px 8px 13px;
		transition: border-color 120ms ease;
	}
	.epic .face {
		padding-bottom: 14px;
	}
	.sheet {
		position: absolute;
		inset: 0;
		transform: translate(var(--o), var(--o));
		border: var(--edge) solid var(--hairline);
		border-radius: 6px;
		background: var(--surface);
	}
	.node:hover .face {
		border-color: color-mix(in srgb, var(--muted-ink) 45%, transparent);
	}
	/* Black edges stay black: a lighter edge on hover would read as disabled. */
	:global(:root:not([data-theme='classic'])) .node:hover .face {
		border-color: var(--hairline);
	}
	/* Waiting work is an outline, not a card: nothing can pick it up yet. */
	.blocked .face {
		border-style: dashed;
		border-color: color-mix(in srgb, var(--muted-ink) 45%, transparent);
		background: color-mix(in srgb, var(--surface) 50%, var(--ground));
	}
	.closed .face {
		opacity: 0.7;
	}
	/* Another project's ticket: a placeholder, not part of this project's work. */
	.stub .face {
		border-style: dashed;
		border-color: color-mix(in srgb, var(--muted-ink) 60%, transparent);
		background: transparent;
	}
	.stub .face > :not(:first-child) {
		opacity: 0.75;
	}
	.dim {
		opacity: 0.22;
	}
	/* Lit nodes sit above the lifted trace layer (z 1); dimmed ones below it. */
	[data-trace],
	.sel {
		z-index: 2;
	}
	[data-trace='up'] .face {
		border-color: var(--trace);
	}
	[data-trace='down'] .face {
		border-color: var(--ink);
	}
	.sel .face,
	.node:focus-visible .face {
		border-color: var(--signal);
		box-shadow: 0 0 0 1px var(--signal), var(--lift);
	}
	/* On the default theme the signal is the edge's own black: the selected card takes the selection wash too. */
	:global(:root:not([data-theme='classic'])) .sel .face {
		background: var(--signal-wash);
	}
	.expand {
		z-index: 3;
	}
</style>
