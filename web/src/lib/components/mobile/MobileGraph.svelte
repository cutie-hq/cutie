<!--
	The phone graph (T-166): no canvas, no pan or zoom, no layout worker.
	One epic at a time (the picker at the top), its open tickets grouped into
	the waves get_plan computes (board.plan mirrors it), each saying what it
	runs after. "Longest chain" highlights the critical path. Tapping a ticket
	shows its chain two levels deep: what it needs above, what it unblocks
	below.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { board } from '$lib/store.svelte';
	import { graph } from '$lib/graph/state.svelte';
	import { longestChain } from '$lib/graph/waves';
	import { epicTree } from '$lib/epics';
	import { fmtId, statusLabel } from '$lib/types';
	import BottomSheet from './BottomSheet.svelte';
	import PriorityGlyph from '../PriorityGlyph.svelte';
	import TicketPicker from '../TicketPicker.svelte';
	import Layers from '@lucide/svelte/icons/layers';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import ChevronLeft from '@lucide/svelte/icons/chevron-left';
	import Check from '@lucide/svelte/icons/check';

	let choosing = $state(false);
	let epicQuery = $state('');
	/** Focus: one ticket's chain, two levels each way. */
	let focus = $state<number | null>(null);

	const epics = $derived.by(epicTree);
	const KEY = $derived(`cutie.phoneEpic:${board.workspace}`);
	let picked = $state<number | null>(
		untrack(() => {
			try {
				const v = Number(localStorage.getItem(`cutie.phoneEpic:${board.workspace}`));
				return Number.isInteger(v) && v > 0 ? v : null;
			} catch {
				return null;
			}
		})
	);
	// The board's epic filter wins, then the last epic picked here, then the first with open work.
	const epic = $derived.by(() => {
		const ok = (n: number | null) => n !== null && board.isEpic(n) && epics.some((e) => e.n === n);
		if (ok(board.epicFilter)) return board.epicFilter;
		if (ok(picked)) return picked;
		return epics.find((e) => board.isContainer(e.n))?.n ?? epics[0]?.n ?? null;
	});
	function pick(n: number) {
		picked = n;
		focus = null;
		choosing = false;
		if (board.epicFilter !== null && board.epicFilter !== n) board.epicFilter = null;
		try {
			localStorage.setItem(KEY, String(n));
		} catch {
			// storage unavailable: this visit still works
		}
	}

	// Backlog: todo statuses ahead of the ready status, as the desktop graph defines it.
	const backlogIds = $derived.by(() => {
		const out = new Set<number>();
		for (const s of board.ordered) {
			if (s.id === board.readyStatusId) return out;
			if (s.category === 'todo') out.add(s.id);
		}
		return new Set<number>();
	});

	const plan = $derived(epic === null ? null : board.plan(epic));
	const depsOf = (n: number) => board.tickets.get(n)?.depends_on ?? [];
	const chain = $derived(plan && graph.critical ? longestChain(plan.waves, depsOf) : []);
	const onChain = $derived(new Set(chain));
	const shownWaves = $derived(
		(plan?.waves ?? []).map((w, i) => ({
			n: i + 1,
			rows: graph.showBacklog ? w : w.filter((x) => !backlogIds.has(board.tickets.get(x)?.status_id ?? 0))
		}))
	);
	const open = $derived(plan ? plan.waves.reduce((c, w) => c + w.length, 0) : 0);

	/** What a row says on its right: who holds it, or where it stands. */
	function standing(x: number): { text: string; cls: string } {
		const r = board.tickets.get(x);
		if (!r) return { text: '', cls: '' };
		if (r.lease) return { text: board.nameOf(r.lease.holder), cls: 'font-semibold text-signal' };
		const p = board.progress(x);
		if (p && board.isContainer(x)) return { text: `${p.done}/${p.total - p.cancelled} done`, cls: 'tnum' };
		if (board.isReady(r)) return { text: 'Ready', cls: 'font-semibold text-[var(--cat-done)]' };
		const st = board.statusById.get(r.status_id);
		const blocked = !board.satisfies(r.status_id) && board.blockedBy(r).length > 0;
		return { text: (st ? statusLabel(st) : '') + (blocked ? ', blocked' : ''), cls: '' };
	}
	const after = (x: number) => {
		const t = board.tickets.get(x);
		return t ? board.blockedBy(t).map(fmtId).join(', ') : '';
	};
	const waveOf = (x: number) => (plan?.waves.findIndex((w) => w.includes(x)) ?? -1) + 1;

	const shownEpics = $derived.by(() => {
		const q = epicQuery.trim().toLowerCase();
		return q ? epics.filter((e) => `${fmtId(e.n)} ${board.tickets.get(e.n)?.title ?? ''}`.toLowerCase().includes(q)) : epics;
	});

	const ft = $derived(focus === null ? undefined : board.tickets.get(focus));
	// `via` is the level-0 ticket a level-1 one is reached through: a diamond lists a ticket under each path, so it keys the row.
	const needs = $derived.by(() => {
		if (!ft) return [];
		const out: { n: number; depth: number; via: number }[] = [];
		for (const d of ft.depends_on ?? []) {
			out.push({ n: d, depth: 0, via: 0 });
			for (const dd of board.tickets.get(d)?.depends_on ?? []) out.push({ n: dd, depth: 1, via: d });
		}
		return out;
	});
	const unblocks = $derived.by(() => {
		if (focus === null) return [];
		const out: { n: number; depth: number; via: number }[] = [];
		for (const d of board.dependents(focus)) {
			out.push({ n: d, depth: 0, via: 0 });
			for (const dd of board.dependents(d)) out.push({ n: dd, depth: 1, via: d });
		}
		return out;
	});
	const focusBlocked = $derived(ft ? board.blockedBy(ft).length : 0);

	const chip = 'h-9 shrink-0 rounded-full brut:rounded-none border px-3 text-[14px] border-hairline bg-surface aria-pressed:border-ink aria-pressed:bg-ink aria-pressed:text-surface';
</script>

{#snippet row(x: number, opts: { dim?: boolean; rail?: boolean } = {})}
	{@const r = board.tickets.get(x)}
	{#if r}
		{@const s = standing(x)}
		{@const a = after(x)}
		<button
			class="relative flex w-full flex-col gap-0.5 border-b border-hairline/70 py-2.5 pr-3.5 pl-4 text-left last:border-b-0 {opts.rail ? 'bg-signal-wash/50' : 'bg-surface'}"
			class:opacity-55={opts.dim}
			onclick={() => (focus = x)}
			aria-label="{fmtId(x)} {r.title}"
		>
			{#if opts.rail}<span class="absolute inset-y-0 left-0 w-1 bg-signal"></span>{/if}
			<span class="flex w-full items-center gap-[7px] text-[13px] text-muted-ink">
				{#if board.isEpic(x)}<Layers class="size-3.5 text-ink" />{:else}<PriorityGlyph p={r.priority} />{/if}
				<span class="tnum">{fmtId(x)}</span>
				<span class="flex-1"></span>
				<span class={s.cls}>{s.text}</span>
			</span>
			<span class="text-[15px] leading-[1.3] font-medium">{r.title}</span>
			{#if a}<span class="text-[13px] text-muted-ink">after {a}</span>{/if}
		</button>
	{/if}
{/snippet}

<div class="h-full overflow-y-auto overscroll-contain pb-6">
	{#if focus !== null && ft}
		<div class="px-4">
			<button class="-ml-2 flex h-11 items-center gap-0.5 px-2 text-[16px] text-signal" onclick={() => (focus = null)}>
				<ChevronLeft class="size-5" />Waves
			</button>
			<h1 class="text-[24px] leading-tight font-bold tracking-[-0.01em]">What {fmtId(focus)} waits on</h1>
			<p class="mt-1 text-[14px] text-muted-ink">
				{#if board.satisfies(ft.status_id)}It is {statusLabel(board.statusById.get(ft.status_id) ?? { name: '' }).toLowerCase()}.
				{:else if focusBlocked}Blocked by {focusBlocked} open {focusBlocked === 1 ? 'ticket' : 'tickets'}.{#if waveOf(focus)}{' '}It can start in wave {waveOf(focus)}.{/if}
				{:else}Nothing open blocks it.{/if}
			</p>

			<div class="relative mt-4 pl-[26px]">
				<span class="absolute top-3 bottom-3 left-[9px] w-0.5 bg-hairline"></span>
				<h2 class="mb-1.5 text-[13px] font-semibold text-muted-ink">Needs</h2>
				{#each needs as x (x.via + '>' + x.n)}
					{@const r = board.tickets.get(x.n)}
					{#if r}
						{@const s = standing(x.n)}
						<div class="relative mb-2" style:margin-left="{x.depth * 22}px">
							<span
								class="absolute top-[18px] size-2.5 rounded-full border-2 bg-surface"
								style:left="{-21 - x.depth * 22}px"
								style:border-color={board.satisfies(r.status_id) || board.isReady(r) ? 'var(--cat-done)' : 'var(--cat-todo)'}
							></span>
							<button class="flex w-full flex-col gap-px rounded-[10px] border border-hairline bg-surface px-3 py-2 text-left" onclick={() => (focus = x.n)}>
								<span class="flex w-full text-[13px] text-muted-ink">{fmtId(x.n)}<span class="flex-1"></span><span class={s.cls}>{s.text}</span></span>
								<span class="text-[15px] font-medium">{r.title}</span>
							</button>
						</div>
					{/if}
				{:else}
					<p class="mb-2 text-[14px] text-muted-ink">Nothing: it depends on no other ticket.</p>
				{/each}

				<div class="relative my-3.5">
					<span class="absolute top-[22px] -left-[22px] size-3.5 rounded-full bg-signal shadow-[0_0_0_4px_var(--signal-wash)]"></span>
					<div class="rounded-xl border-2 border-signal bg-surface p-3.5">
						<div class="flex text-[13px] text-muted-ink">{fmtId(focus)}<span class="flex-1"></span><span class="font-semibold">{standing(focus).text}</span></div>
						<div class="mt-0.5 text-[18px] leading-tight font-bold">{ft.title}</div>
						<div class="mt-2.5 flex flex-wrap gap-2">
							<button class="h-10 rounded-[10px] bg-primary px-3.5 text-[14px] font-semibold text-primary-foreground" onclick={() => board.openTicket(focus!)}>Open ticket</button>
							{#if board.canWrite}
								{@const f = focus}
								<TicketPicker exclude={[f, ...(ft.depends_on ?? [])]} onpick={(d) => board.patch(f, { depends_on: [...(ft.depends_on ?? []), d] })}>
									{#snippet trigger()}
										<span class="inline-flex h-10 items-center rounded-[10px] border border-hairline px-3.5 text-[14px] font-medium">Add dependency</span>
									{/snippet}
								</TicketPicker>
							{/if}
						</div>
					</div>
				</div>

				<h2 class="mb-1.5 text-[13px] font-semibold text-muted-ink">Unblocks</h2>
				{#each unblocks as x (x.via + '>' + x.n)}
					{@const r = board.tickets.get(x.n)}
					{#if r}
						{@const others = (r.depends_on ?? []).filter((d) => d !== focus && !board.satisfies(board.tickets.get(d)?.status_id ?? 0))}
						<div class="relative mb-2" style:margin-left="{x.depth * 22}px">
							<span class="absolute top-[18px] size-2.5 rounded-full border-2 border-[var(--cat-todo)] bg-surface" style:left="{-21 - x.depth * 22}px"></span>
							<button class="flex w-full flex-col gap-px rounded-[10px] border border-hairline bg-surface px-3 py-2 text-left" onclick={() => (focus = x.n)}>
								<span class="flex w-full text-[13px] text-muted-ink"
									>{fmtId(x.n)}<span class="flex-1"></span>{#if x.depth === 0 && others.length}<span>also after {others.map(fmtId).join(', ')}</span>{/if}</span
								>
								<span class="text-[15px] font-medium">{r.title}</span>
							</button>
						</div>
					{/if}
				{:else}
					<p class="text-[14px] text-muted-ink">Nothing waits on it.</p>
				{/each}
			</div>
		</div>
	{:else if epic === null}
		<div class="px-4 pt-6">
			<p class="text-[17px] font-semibold">No epics yet</p>
			<p class="mt-1 text-[15px] text-muted-ink">
				On a phone the graph shows one epic's tickets in waves: what can run in parallel, and what waits on what. Give a ticket a parent to make it an epic.
			</p>
		</div>
	{:else}
		{@const et = board.tickets.get(epic)}
		<div class="px-4">
			<button class="flex h-11 max-w-full items-center gap-2 text-[22px] font-bold tracking-[-0.01em]" onclick={() => (choosing = true)} aria-label="Epic: {et?.title}. Pick another">
				<Layers class="size-5 shrink-0" />
				<span class="truncate">{et?.title}</span>
				<ChevronDown class="size-[18px] shrink-0 text-muted-ink" />
			</button>
			<p class="text-[14px] text-muted-ink">
				{fmtId(epic)}: {open} open {open === 1 ? 'ticket' : 'tickets'} in {plan?.waves.length ?? 0}
				{plan?.waves.length === 1 ? 'wave' : 'waves'}.{#if plan?.done.length && !graph.showDone}{' '}{plan.done.length} done {plan.done.length === 1 ? 'is' : 'are'} hidden.{/if}
			</p>
			<div class="mt-3 flex gap-2 overflow-x-auto [scrollbar-width:none]">
				<button class={chip} aria-pressed={graph.critical} onclick={() => graph.setCritical(!graph.critical)}>Longest chain</button>
				<button class={chip} aria-pressed={graph.showDone} onclick={() => graph.setDone(!graph.showDone)}>Show done</button>
				<button class={chip} aria-pressed={graph.showBacklog} onclick={() => graph.setBacklog(!graph.showBacklog)}>Show backlog</button>
			</div>
		</div>
		{#if graph.critical && chain.length > 1}
			<div class="mx-4 mt-3 rounded-xl bg-signal-wash px-3.5 py-2.5 text-[14px]">
				<strong class="font-semibold">Longest chain: {chain.length} tickets.</strong>
				{fmtId(chain[0])}, then {chain.slice(1).map(fmtId).join(', ')}. Nothing in it can run in parallel.
			</div>
		{/if}
		<div class="mt-3 flex flex-col gap-3.5 px-4">
			{#each shownWaves as w (w.n)}
				{#if w.rows.length}
					<section aria-label="Wave {w.n}">
						<div class="mb-1.5 flex items-baseline gap-2">
							<h2 class="text-[16px] font-bold">Wave {w.n}</h2>
							<span class="text-[13px] text-muted-ink">{w.n === 1 ? 'first' : w.n === shownWaves.length ? 'last' : `after wave ${w.n - 1}`}</span>
						</div>
						<div class="overflow-hidden rounded-xl border border-hairline">
							{#each w.rows as x (x)}{@render row(x, { rail: onChain.has(x), dim: graph.critical && chain.length > 1 && !onChain.has(x) })}{/each}
						</div>
					</section>
				{/if}
			{:else}
				<p class="text-[15px] text-muted-ink">Everything in this epic is done.</p>
			{/each}
			{#if graph.showDone && plan?.done.length}
				<section aria-label="Done">
					<h2 class="mb-1.5 text-[16px] font-bold">Done</h2>
					<div class="overflow-hidden rounded-xl border border-hairline">
						{#each plan.done as x (x)}{@render row(x, { dim: true })}{/each}
					</div>
				</section>
			{/if}
		</div>
	{/if}
</div>

<BottomSheet bind:open={choosing} label="Pick an epic" title="Pick an epic" class="h-[calc(100dvh-48px)]">
	<input
		bind:value={epicQuery}
		type="search"
		aria-label="Find an epic"
		placeholder="Find an epic"
		class="mt-3 mb-1 h-11 w-full rounded-[10px] border border-hairline bg-transparent px-3 text-[16px] outline-none focus:border-signal"
	/>
	{#each shownEpics.slice(0, 300) as e (e.n)}
		<button class="flex min-h-12 w-full items-center gap-2 border-b border-hairline/70 text-left text-[15px]" onclick={() => pick(e.n)}>
			<Check class="size-4 shrink-0 {epic === e.n ? 'text-signal' : 'invisible'}" />
			<span class="flex min-w-0 items-center gap-1.5" style:padding-left="{e.depth * 14}px">
				<span class="shrink-0 text-[13px] text-muted-ink">{fmtId(e.n)}</span>
				<span class="truncate">{board.tickets.get(e.n)?.title}</span>
			</span>
		</button>
	{:else}
		<p class="py-3 text-[14px] text-muted-ink">No epic matches.</p>
	{/each}
</BottomSheet>
