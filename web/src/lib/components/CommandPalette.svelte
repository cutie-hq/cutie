<script lang="ts">
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { toggleMode } from 'mode-watcher';
	import { currentTheme, toggleTheme } from '$lib/theme';
	import * as Command from '$lib/components/ui/command';
	import { board } from '$lib/store.svelte';
	import { fmtId, idMatcher, statusLabel, type Ticket } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';

	let q = $state('');

	const open = $derived(board.open);
	const actions = $derived([
		// The open ticket comes first: it is what the palette was likely opened over.
		...(open !== null
			? [
					{
						label: board.view === 'full' ? `Show ${fmtId(open)} in the side panel` : `Open ${fmtId(open)} in full view`,
						key: 'F',
						run: () => board.toggleView()
					},
					{ label: `Close ${fmtId(open)}`, key: 'Esc', run: () => board.closeTicket() }
				]
			: []),
		...(board.canCreate ? [{ label: 'Create ticket', key: 'C', run: () => (board.creating = true) }] : []),
		// The rail switches projects too, but it isn't shown on narrow screens.
		...(board.projects.length > 1
			? [
					...board.projects.map((p) => ({ label: `Project: ${p.prefix} · ${p.name}`, key: '', run: () => board.showProject(p.id) })),
					{ label: 'All projects', key: '', run: () => board.showProject(null) }
				]
			: []),
		{ label: 'Go to board', key: 'B', run: () => goto(board.viewHref('/board')) },
		{ label: 'Go to list', key: 'L', run: () => goto(board.viewHref('/list')) },
		{ label: 'Go to graph', key: 'G', run: () => goto(board.viewHref('/graph')) },
		{ label: 'Go to agents', key: 'A', run: () => goto(board.viewHref('/agents')) },
		{ label: 'Workspace settings', key: '', run: () => goto('/settings') },
		{ label: 'Toggle dark theme', key: '', run: toggleMode },
		{ label: currentTheme() === 'classic' ? 'Switch to cutie theme' : 'Switch to Classic theme', key: '', run: toggleTheme },
		// The simulator's agents only exist in dev:mock; a real server's agents can't be paused.
		...(board.mock ? [{ label: board.sim.paused ? 'Resume agents' : 'Pause agents', key: '', run: () => board.setPaused(!board.sim.paused) }] : []),
		{ label: 'Clear filters', key: 'X', run: () => board.clearFilters() }
	]);
	const shownActions = $derived(actions.filter((a) => a.label.toLowerCase().includes(q.trim().toLowerCase())));

	const tickets = $derived.by(() => {
		const s = q.trim().toLowerCase();
		if (!s) return [];
		const id = idMatcher(s, board.prefixes);
		const out: Ticket[] = [];
		for (const t of untrack(() => [...board.tickets.values()]).reverse()) {
			if (id ? id(t.n) : t.title.toLowerCase().includes(s)) out.push(t);
			if (out.length >= 40) break;
		}
		return out;
	});

	function run(fn: () => unknown) {
		board.palette = false;
		q = '';
		fn();
	}
</script>

<!-- z-[60]: the palette opens over the ticket full view (also a z-50 dialog). -->
<Command.Dialog bind:open={board.palette} shouldFilter={false} class="z-[60]" title="Command palette" description="Jump to a ticket or run a command">
	<Command.Input placeholder="Jump to a ticket, or type a command" bind:value={q} />
	<Command.List class="max-h-[420px]">
		<Command.Empty>Nothing matches “{q}”.</Command.Empty>
		{#if tickets.length}
			<Command.Group heading="Tickets">
				{#each tickets as t (t.n)}
					{@const s = board.statusById.get(t.status_id)}
					<Command.Item value="t{t.n}" onSelect={() => run(() => board.openTicket(t.n))}>
						<TicketId n={t.n} class="w-14 shrink-0 text-muted-ink" />
						<span class="truncate">{t.title}</span>
						<span class="ml-auto shrink-0 text-[12px] text-muted-ink">{s ? statusLabel(s) : ''}</span>
					</Command.Item>
				{/each}
			</Command.Group>
		{/if}
		{#if shownActions.length}
			<Command.Group heading="Commands">
				{#each shownActions as a (a.label)}
					<Command.Item value={a.label} onSelect={() => run(a.run)}>
						{a.label}
						{#if a.key}<Command.Shortcut>{a.key}</Command.Shortcut>{/if}
					</Command.Item>
				{/each}
			</Command.Group>
		{/if}
	</Command.List>
</Command.Dialog>
