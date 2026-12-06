<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import * as Popover from '$lib/components/ui/popover';
	import * as Command from '$lib/components/ui/command';
	import { board } from '$lib/store.svelte';
	import { idMatcher, type Ticket } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';

	let {
		exclude = [],
		onpick,
		trigger,
		triggerClass = 'w-fit',
		placeholder = 'Search by ID or title'
	}: { exclude?: number[]; onpick: (n: number) => void; trigger: Snippet; triggerClass?: string; placeholder?: string } = $props();

	let open = $state(false);
	let q = $state('');

	/** Hand-rolled search: the command list never sees more than 30 rows. */
	const results = $derived.by(() => {
		const s = q.trim().toLowerCase();
		const id = idMatcher(s, board.prefixes);
		const out: Ticket[] = [];
		const skip = new Set(exclude);
		for (const t of untrack(() => [...board.tickets.values()]).reverse()) {
			if (skip.has(t.n)) continue;
			if (id ? id(t.n) : t.title.toLowerCase().includes(s)) out.push(t);
			if (out.length >= 30) break;
		}
		return out;
	});
</script>

<Popover.Root bind:open>
	<Popover.Trigger class={triggerClass}>{@render trigger()}</Popover.Trigger>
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
						<TicketId n={t.n} class="min-w-14 shrink-0 whitespace-nowrap text-muted-ink" />
						<span class="truncate">{t.title}</span>
					</Command.Item>
				{/each}
			</Command.List>
		</Command.Root>
	</Popover.Content>
</Popover.Root>
