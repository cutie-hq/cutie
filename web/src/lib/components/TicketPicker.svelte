<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import * as Popover from '$lib/components/ui/popover';
	import * as Command from '$lib/components/ui/command';
	import { board } from '$lib/store.svelte';
	import { fmtId, type Ticket } from '$lib/types';

	let {
		exclude = [],
		onpick,
		trigger,
		placeholder = 'Search by ID or title'
	}: { exclude?: number[]; onpick: (n: number) => void; trigger: Snippet; placeholder?: string } = $props();

	let open = $state(false);
	let q = $state('');

	/** Hand-rolled search: the command list never sees more than 30 rows. */
	const results = $derived.by(() => {
		const s = q.trim().toLowerCase();
		const id = /^t?-?(\d+)$/.exec(s)?.[1];
		const out: Ticket[] = [];
		const skip = new Set(exclude);
		for (const t of untrack(() => [...board.tickets.values()]).reverse()) {
			if (skip.has(t.n)) continue;
			if (id ? String(t.n).startsWith(id) : t.title.toLowerCase().includes(s)) out.push(t);
			if (out.length >= 30) break;
		}
		return out;
	});
</script>

<Popover.Root bind:open>
	<Popover.Trigger class="w-fit">{@render trigger()}</Popover.Trigger>
	<Popover.Content class="w-96 p-0" align="start">
		<Command.Root shouldFilter={false}>
			<Command.Input {placeholder} bind:value={q} />
			<Command.List>
				<Command.Empty>No ticket matches “{q}”.</Command.Empty>
				{#each results as t (t.n)}
					<Command.Item
						value={String(t.n)}
						onSelect={() => {
							onpick(t.n);
							open = false;
							q = '';
						}}
					>
						<span class="tnum min-w-14 shrink-0 whitespace-nowrap text-muted-ink">{fmtId(t.n)}</span>
						<span class="truncate">{t.title}</span>
					</Command.Item>
				{/each}
			</Command.List>
		</Command.Root>
	</Popover.Content>
</Popover.Root>
