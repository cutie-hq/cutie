<!--
	Settings → Statuses on a phone (T-166). Tap a status to rename it, change
	its category or move it; Move earlier / Move later replace the desktop's
	arrows. Each save sends the whole list, as the desktop's Save does.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { CATEGORY_ORDER, statusLabel, type Category, type Status } from '$lib/types';
	import BottomSheet from '../BottomSheet.svelte';
	import Screen from './Screen.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import * as kit from '../kit';

	const counts = $derived.by(() => {
		void board.rev;
		const c = new Map<number, number>();
		for (const t of board.tickets.values()) c.set(t.status_id, (c.get(t.status_id) ?? 0) + 1);
		return c;
	});
	const catHelp: Record<Category, string> = {
		todo: 'Waiting. Agents claim from here.',
		active: 'Being worked on: agents hold leases here.',
		done: 'Finished. Unblocks dependents.',
		cancelled: 'Dropped. Also unblocks dependents.'
	};

	/** The list being edited: board order, the open status's draft in place. */
	let draft = $state<Status[] | null>(null);
	/** Index of the open status in `draft`. */
	let at = $state(0);
	let busy = $state(false);
	const s = $derived(draft?.[at]);
	const count = $derived(s?.id ? (counts.get(s.id) ?? 0) : 0);
	const isNew = $derived(s?.id === 0);

	function open(id: number) {
		draft = board.ordered.map((x) => ({ ...x }));
		at = draft.findIndex((x) => x.id === id);
	}
	function add() {
		draft = [...board.ordered.map((x) => ({ ...x })), { id: 0, name: 'new_status', category: 'active', position: 0 }];
		at = draft.length - 1;
	}
	/** Board order is category first, so a status moves among its own category's. */
	function shift(d: -1 | 1) {
		if (!draft || !s) return;
		const j = at + d;
		if (j < 0 || j >= draft.length || draft[j].category !== s.category) return;
		[draft[at], draft[j]] = [draft[j], draft[at]];
		at = j;
	}
	const canShift = (d: -1 | 1) => !!draft && !!s && draft[at + d]?.category === s.category;
	const sameCat = $derived(draft && s ? draft.filter((x) => x.category === s.category) : []);
	const place = $derived(s ? sameCat.indexOf(s) + 1 : 0);

	async function commit(next: Status[]) {
		busy = true;
		// Board order: by category, then the order here; position counts within each category.
		const sorted = CATEGORY_ORDER.flatMap((c) => next.filter((x) => x.category === c));
		const per = new Map<Category, number>();
		const out = sorted.map((x) => {
			const p = per.get(x.category) ?? 0;
			per.set(x.category, p + 1);
			return { ...x, name: x.name.trim(), position: p };
		});
		const ok = await board.saveStatuses(out);
		busy = false;
		if (ok) draft = null;
	}
	function ordinal(n: number) {
		const suffix = ['th', 'st', 'nd', 'rd'];
		const v = n % 100;
		return n + (suffix[(v - 20) % 10] || suffix[v] || suffix[0]);
	}
</script>

<Screen title="Statuses" intro="Every status is a queue agents claim from. The order here is the board’s order.">
	{#snippet action()}
		{#if board.isAdmin}<button class={kit.action} onclick={add}>Add status</button>{/if}
	{/snippet}
	<div class={kit.rows}>
		{#each board.ordered as x (x.id)}
			{@const c = counts.get(x.id) ?? 0}
			<button class={kit.row} disabled={!board.isAdmin} onclick={() => open(x.id)} aria-label="Status {statusLabel(x)}">
				<span class="h-[26px] w-1 shrink-0 rounded-full" style:background="var(--cat-{x.category})"></span>
				<span class="flex min-w-0 flex-1 flex-col">
					<span class="font-semibold">{statusLabel(x)}</span>
					<span class="text-[14px] text-muted-ink">{c.toLocaleString()} {c === 1 ? 'ticket' : 'tickets'}</span>
				</span>
				<span class="rounded-md bg-muted px-2 py-0.5 text-[13px] text-muted-ink">{x.category}</span>
				{#if board.isAdmin}<ChevronRight class="size-4 shrink-0 text-muted-ink" />{/if}
			</button>
		{/each}
	</div>
	<p class="mt-3 {kit.hint}">{board.isAdmin ? 'Tap a status to rename it, change its category or move it.' : 'Only an admin can change statuses.'}</p>
</Screen>

<BottomSheet open={draft !== null && !!s} onclose={() => (draft = null)} label={isNew ? 'New status' : (s?.name ?? '')} title={isNew ? 'New status' : (s?.name ?? '')}>
	{#if s && draft}
		<div class="mt-4 flex flex-col gap-4">
			<label class={kit.field}>
				Name
				<input bind:value={s.name} maxlength={64} autocapitalize="none" class={kit.input} />
			</label>
			<div>
				<span id="cat-l" class="mb-1.5 block text-[15px] font-medium">Category</span>
				<div role="radiogroup" aria-labelledby="cat-l" class="{kit.seg} grid-cols-4">
					{#each CATEGORY_ORDER as c (c)}
						<button role="radio" aria-checked={s.category === c} class="{kit.segOpt} text-[14px]" onclick={() => (s.category = c)}>{c}</button>
					{/each}
				</div>
				<span class="mt-1.5 block {kit.hint}">{catHelp[s.category]}</span>
			</div>
			{#if s.category === 'todo' || s.category === 'active'}
				<label class="flex min-h-11 items-center gap-3 text-[15px]">
					<input type="checkbox" bind:checked={s.satisfies_deps} class="size-5 accent-[var(--signal)]" />
					<span class="flex-1">Reaching it unblocks dependents</span>
				</label>
			{/if}
			{#if !isNew}
				<div>
					<span class="mb-1.5 block text-[15px] font-medium">Board position: {ordinal(place)} of {sameCat.length} {s.category}</span>
					<div class="grid grid-cols-2 gap-2">
						<button class="{kit.secondary} h-[46px] text-[15px]" disabled={!canShift(-1)} onclick={() => shift(-1)}>Move earlier</button>
						<button class="{kit.secondary} h-[46px] text-[15px]" disabled={!canShift(1)} onclick={() => shift(1)}>Move later</button>
					</div>
				</div>
			{/if}
			<button class={kit.primary} disabled={busy || !s.name.trim()} onclick={() => draft && commit(draft)}>{isNew ? 'Add status' : 'Save'}</button>
			{#if !isNew}
				<button
					class="{kit.secondary} text-destructive"
					disabled={busy || count > 0}
					onclick={() => draft && commit(draft.filter((_, j) => j !== at))}>Delete status</button
				>
				{#if count > 0}<p class={kit.hint}>Delete is off while {count.toLocaleString()} {count === 1 ? 'ticket is' : 'tickets are'} in {s.name}. Move them elsewhere first.</p>{/if}
			{/if}
		</div>
	{/if}
</BottomSheet>
