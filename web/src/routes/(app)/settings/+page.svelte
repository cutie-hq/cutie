<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { board } from '$lib/store.svelte';
	import { CATEGORY_ORDER, type Category, type Status } from '$lib/types';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import Trash from '@lucide/svelte/icons/trash-2';
	import Plus from '@lucide/svelte/icons/plus';

	const clone = () => board.ordered.map((s) => ({ ...s }));
	let rows = $state<Status[]>(clone());
	let saving = $state(false);
	const shape = (xs: Status[]) =>
		JSON.stringify(xs.map((s) => [s.id, s.name.trim(), s.category, !!s.satisfies_deps]));
	const dirty = $derived(shape(rows) !== shape(board.ordered));

	const catHelp: Record<Category, string> = {
		todo: 'Waiting. Agents claim from here.',
		active: 'Being worked on.',
		done: 'Finished. Unblocks dependents.',
		cancelled: 'Dropped. Also unblocks dependents.'
	};

	function move(i: number, d: number) {
		const j = i + d;
		if (j < 0 || j >= rows.length) return;
		[rows[i], rows[j]] = [rows[j], rows[i]];
	}

	async function save() {
		saving = true;
		// Position is the order within each category, as the engine expects.
		const per = new Map<Category, number>();
		const next = rows.map((s) => {
			const p = per.get(s.category) ?? 0;
			per.set(s.category, p + 1);
			return { ...s, position: p };
		});
		if (await board.saveStatuses(next)) rows = clone();
		saving = false;
	}

	const labelCounts = $derived.by(() => {
		void board.rev;
		const c = new Map<number, number>();
		for (const t of board.tickets.values()) for (const l of t.labels ?? []) c.set(l, (c.get(l) ?? 0) + 1);
		return c;
	});
</script>

<svelte:head><title>Settings · quick-ticket</title></svelte:head>

<div class="h-full overflow-y-auto px-4 pb-16">
	<div class="max-w-[760px]">
		<section class="mt-2 rounded-lg border border-hairline bg-surface">
			<header class="border-b border-hairline px-5 py-4">
				<h2 class="text-[15px] font-semibold">Statuses</h2>
				<p class="mt-1 max-w-[62ch] text-muted-ink">
					Every status is a queue agents can claim from. Its category decides what the system does with it; the order
					here is the board’s column order.
				</p>
			</header>
			<div class="overflow-x-auto">
				<table class="w-full min-w-[620px] text-left">
					<thead class="text-[12px] text-muted-ink">
						<tr class="border-b border-hairline">
							<th class="w-16 px-5 py-2 font-medium">Order</th>
							<th class="px-2 py-2 font-medium">Name</th>
							<th class="px-2 py-2 font-medium">Category</th>
							<th class="px-2 py-2 font-medium" title="Dependents can start once a ticket reaches this status">Unblocks</th>
							<th class="px-2 py-2 text-right font-medium">Tickets</th>
							<th class="w-12 px-5"></th>
						</tr>
					</thead>
					<tbody>
						{#each rows as s, i (s.id || `new-${i}`)}
							{@const count = s.id ? (board.totals.get(s.id)?.all ?? 0) : 0}
							<tr class="border-b border-hairline/70 last:border-0">
								<td class="px-5 py-1.5">
									<div class="flex text-muted-ink">
										<button class="rounded p-1 hover:bg-accent hover:text-ink disabled:opacity-30" disabled={i === 0} onclick={() => move(i, -1)} aria-label="Move up"><ArrowUp class="size-3.5" /></button>
										<button class="rounded p-1 hover:bg-accent hover:text-ink disabled:opacity-30" disabled={i === rows.length - 1} onclick={() => move(i, 1)} aria-label="Move down"><ArrowDown class="size-3.5" /></button>
									</div>
								</td>
								<td class="px-2 py-1.5">
									<div class="flex items-center gap-2">
										<span class="h-3.5 w-[3px] rounded-full" style:background="var(--cat-{s.category})"></span>
										<input bind:value={s.name} class="h-8 w-40 rounded-md border border-transparent bg-transparent px-2 hover:border-hairline focus:border-signal focus:outline-none" aria-label="Status name" />
									</div>
								</td>
								<td class="px-2 py-1.5">
									<select bind:value={s.category} class="h-8 rounded-md border border-hairline bg-surface px-2" aria-label="Category" title={catHelp[s.category]}>
										{#each CATEGORY_ORDER as c (c)}<option value={c}>{c}</option>{/each}
									</select>
								</td>
								<td class="px-2 py-1.5">
									{#if s.category === 'done' || s.category === 'cancelled'}
										<span class="text-muted-ink">Always</span>
									{:else}
										<input type="checkbox" bind:checked={s.satisfies_deps} class="accent-[var(--signal)]" aria-label="Reaching {s.name} unblocks dependents" />
									{/if}
								</td>
								<td class="tnum px-2 py-1.5 text-right text-muted-ink">{count.toLocaleString()}</td>
								<td class="px-5 py-1.5 text-right">
									<button
										class="rounded p-1 text-muted-ink hover:bg-accent hover:text-destructive disabled:opacity-30 disabled:hover:bg-transparent"
										disabled={count > 0}
										title={count > 0 ? 'Move its tickets elsewhere before deleting' : 'Delete status'}
										onclick={() => (rows = rows.filter((_, j) => j !== i))}
										aria-label="Delete {s.name}"><Trash class="size-3.5" /></button
									>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
			<footer class="flex items-center gap-2 border-t border-hairline px-5 py-3">
				{#if !board.isAdmin}
					<p class="text-[12.5px] text-muted-ink">Only an admin token can change statuses.</p>
				{:else}
				<Button variant="ghost" size="sm" onclick={() => rows.push({ id: 0, name: 'new_status', category: 'active', position: 0 })}>
					<Plus class="size-4" /> Add status
				</Button>
				{#if dirty}
					<Button variant="ghost" size="sm" class="ml-auto" onclick={() => (rows = clone())}>Discard</Button>
					<Button size="sm" disabled={saving} onclick={save}>Save statuses</Button>
				{/if}
				{/if}
			</footer>
		</section>

		<section class="mt-4 rounded-lg border border-hairline bg-surface">
			<header class="border-b border-hairline px-5 py-4">
				<h2 class="text-[15px] font-semibold">Labels</h2>
				<p class="mt-1 max-w-[62ch] text-muted-ink">Created on first use. Use <code>key:value</code> names so agents can filter by key.</p>
			</header>
			<ul class="grid grid-cols-[repeat(auto-fill,minmax(180px,1fr))] gap-x-6 px-5 py-3">
				{#each board.labels as l (l.id)}
					<li class="flex items-center justify-between py-1">
						<span>{l.name}</span>
						<span class="tnum text-muted-ink">{(labelCounts.get(l.id) ?? 0).toLocaleString()}</span>
					</li>
				{/each}
			</ul>
		</section>

		<section id="about" class="mt-4 rounded-lg border border-hairline bg-surface">
			<header class="border-b border-hairline px-5 py-4">
				<h2 class="text-[15px] font-semibold">About</h2>
			</header>
			<dl class="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1 px-5 py-3">
				<dt class="text-muted-ink">Server</dt>
				<dd class="font-mono">{board.serverVersion}</dd>
				<dt class="text-muted-ink">Web UI</dt>
				<dd class="font-mono">{board.uiVersion}</dd>
			</dl>
			{#if board.versionMismatch}
				<p class="border-t border-hairline px-5 py-3 text-expiring">
					This page is from a different build than the server. Reload to update it.
				</p>
			{/if}
		</section>
	</div>
</div>
