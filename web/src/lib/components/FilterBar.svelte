<script lang="ts">
	import * as Popover from '$lib/components/ui/popover';
	import * as Command from '$lib/components/ui/command';
	import { board } from '$lib/store.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import Search from '@lucide/svelte/icons/search';
	import Check from '@lucide/svelte/icons/check';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import X from '@lucide/svelte/icons/x';
	import Layers from '@lucide/svelte/icons/layers';
	import Pin from '@lucide/svelte/icons/pin';
	import { pins } from '$lib/pins.svelte';
	import { fmtId } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';

	const chip =
		'inline-flex h-8 items-center gap-1.5 rounded-md border border-hairline bg-surface px-2.5 text-[12.5px] text-muted-ink hover:text-ink data-[on=true]:border-ink/40 data-[on=true]:text-ink';

	// Epics in tree order (each followed by its sub-epics), with their depth.
	const epics = $derived.by(() => {
		const kids = board.tree.kids;
		const out: { n: number; depth: number }[] = [];
		const visit = (n: number, depth: number) => {
			out.push({ n, depth });
			for (const k of kids.get(n) ?? []) if (kids.has(k) && depth < 8) visit(k, depth + 1);
		};
		// The project in view's epics (with every project shown, all of them).
		const project = board.currentProject;
		const roots = [...kids.keys()].filter((n) => {
			const t = board.tickets.get(n);
			if (project !== null && t?.project !== project) return false;
			const p = t?.parent;
			return !p || !kids.has(p) || (project !== null && board.tickets.get(p)?.project !== project);
		});
		for (const n of roots.sort((a, b) => a - b)) visit(n, 0);
		return out;
	});
	const epicText = $derived(board.hideEpics ? 'Epics hidden' : 'Epics');

	const labelText = $derived(
		board.labelFilter.length === 0
			? 'Labels'
			: board.labelFilter.length === 1
				? board.labelById.get(board.labelFilter[0])?.name
				: `${board.labelFilter.length} labels`
	);
</script>

<div class="flex min-w-0 flex-wrap items-center gap-1.5">
	<label class="relative flex items-center">
		<Search class="pointer-events-none absolute left-2.5 size-3.5 text-muted-ink" />
		<input
			id="search"
			bind:value={board.q}
			placeholder="Search title, body or ID"
			class="h-8 w-56 rounded-md border border-hairline bg-surface pr-8 pl-8 text-[13px] placeholder:text-muted-ink focus:border-signal focus:outline-none"
			onkeydown={(e) => e.key === 'Escape' && (e.currentTarget as HTMLElement).blur()}
		/>
		<kbd class="pointer-events-none absolute right-2 rounded border border-hairline px-1 text-[11px] text-muted-ink">/</kbd>
	</label>

	<Popover.Root>
		<Popover.Trigger class={chip} data-on={board.labelFilter.length > 0}>
			{labelText}
			<ChevronDown class="size-3" />
		</Popover.Trigger>
		<Popover.Content class="w-60 p-0" align="start">
			<Command.Root>
				<Command.Input placeholder="Find a label" />
				<Command.List>
					<Command.Empty>No label by that name.</Command.Empty>
					{#each board.labels as l (l.id)}
						<Command.Item value={l.name} onSelect={() => board.toggleLabel(l.id)}>
							<Check class="size-3.5 {board.labelFilter.includes(l.id) ? '' : 'invisible'}" />
							{l.name}
							{#if pins.has(l.name)}<Pin class="ml-auto size-3 text-muted-ink" aria-label="Pinned" />{/if}
						</Command.Item>
					{/each}
				</Command.List>
			</Command.Root>
		</Popover.Content>
	</Popover.Root>

	<Popover.Root>
		<Popover.Trigger class={chip} data-on={board.assigneeFilter !== null}>
			{board.assigneeFilter === null
				? 'People and agents'
				: board.assigneeFilter === ''
					? 'Unassigned'
					: board.assigneeFilter === board.me
						? 'Assigned to me'
						: board.nameOf(board.assigneeFilter)}
			<ChevronDown class="size-3" />
		</Popover.Trigger>
		<Popover.Content class="w-60 p-0" align="start">
			<Command.Root>
				<Command.Input placeholder="Find someone" />
				<Command.List>
					<Command.Empty>Nobody by that name.</Command.Empty>
					<Command.Item value="__anyone" onSelect={() => (board.assigneeFilter = null)}>
						<Check class="size-3.5 {board.assigneeFilter === null ? '' : 'invisible'}" /> Anyone
					</Command.Item>
					<Command.Item value="__unassigned" onSelect={() => (board.assigneeFilter = '')}>
						<Check class="size-3.5 {board.assigneeFilter === '' ? '' : 'invisible'}" /> Unassigned
					</Command.Item>
					{#if board.me}
						<Command.Item value="__me" onSelect={() => (board.assigneeFilter = board.me)}>
							<Check class="size-3.5 {board.assigneeFilter === board.me ? '' : 'invisible'}" /> Assigned to me
						</Command.Item>
					{/if}
					{#each board.assignees as a (a)}
						<Command.Item value="{a} {board.nameOf(a)}" onSelect={() => (board.assigneeFilter = a)}>
							<Check class="size-3.5 {board.assigneeFilter === a ? '' : 'invisible'}" />
							<span class="truncate" class:text-signal={board.isAgent(a)}>{board.nameOf(a)}</span>
							{#if board.nameOf(a) !== a}<span class="ml-auto truncate text-[11.5px] text-muted-ink">{a}</span>{/if}
						</Command.Item>
					{/each}
				</Command.List>
			</Command.Root>
		</Popover.Content>
	</Popover.Root>

	{#if board.me}
		<button
			type="button"
			class={chip}
			data-on={board.reporterFilter !== null}
			aria-pressed={board.reporterFilter !== null}
			onclick={() => (board.reporterFilter = board.reporterFilter === null ? board.me : null)}
		>
			Reported by me
		</button>
	{/if}

	<Popover.Root>
		<Popover.Trigger class="{chip} max-w-64" data-on={board.epicFilter !== null || board.hideEpics}>
			<Layers class="size-3.5 shrink-0" />
			<span class="truncate"
				>{#if board.epicFilter !== null}In <TicketId n={board.epicFilter} /> {board.tickets.get(board.epicFilter)?.title ?? ''}{:else}{epicText}{/if}</span
			>
			<ChevronDown class="size-3 shrink-0" />
		</Popover.Trigger>
		<Popover.Content class="w-80 p-0" align="start">
			<Command.Root>
				<Command.Input placeholder="Find an epic" />
				<Command.List>
					<Command.Empty>No epic by that name.</Command.Empty>
					<Command.Item value="__all" onSelect={() => (board.epicFilter = null)}>
						<Check class="size-3.5 {board.epicFilter === null ? '' : 'invisible'}" /> All tickets
					</Command.Item>
					<Command.Item value="__hide" onSelect={() => (board.hideEpics = !board.hideEpics)}>
						<Check class="size-3.5 {board.hideEpics ? '' : 'invisible'}" /> Hide the epics themselves
					</Command.Item>
					<Command.Separator />
					{#each epics as e (e.n)}
						{@const et = board.tickets.get(e.n)}
						<Command.Item value="{fmtId(e.n)} {et?.title ?? ''}" onSelect={() => (board.epicFilter = board.epicFilter === e.n ? null : e.n)}>
							<Check class="size-3.5 shrink-0 {board.epicFilter === e.n ? '' : 'invisible'}" />
							<span class="flex min-w-0 items-center gap-1.5" style:padding-left="{e.depth * 14}px">
								<TicketId n={e.n} class="shrink-0 text-muted-ink" />
								<span class="truncate">{et?.title}</span>
							</span>
						</Command.Item>
					{/each}
				</Command.List>
			</Command.Root>
		</Popover.Content>
	</Popover.Root>

	<div class="inline-flex h-8 items-center rounded-md border border-hairline bg-surface p-0.5" role="group" aria-label="Priority filter">
		{#each [0, 1, 2, 3] as p (p)}
			<button
				onclick={() => (board.priorityFilter = board.priorityFilter === p ? null : p)}
				class="inline-flex h-full items-center gap-1 rounded px-1.5 text-[12px] text-muted-ink hover:text-ink"
				class:!bg-ink={board.priorityFilter === p}
				class:!text-surface={board.priorityFilter === p}
				aria-pressed={board.priorityFilter === p}
				title="Only P{p}"
			>
				<PriorityGlyph {p} />P{p}
			</button>
		{/each}
	</div>

	{#if board.filtering}
		<button title="Clear filters (x)" onclick={() => board.clearFilters()} class="inline-flex h-8 items-center gap-1 px-1.5 text-[12.5px] text-muted-ink hover:text-ink">
			<X class="size-3.5" /> Clear
		</button>
	{/if}
	<!-- Last in the row, so appearing never moves the chips; always present, so screen readers announce the change. -->
	<span role="status" class="text-[12px] text-muted-ink">{board.searchTooBroad !== null ? 'Too many matches — keep typing' : ''}</span>
</div>
