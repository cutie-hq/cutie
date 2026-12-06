<script lang="ts">
	import * as Popover from '$lib/components/ui/popover';
	import * as Command from '$lib/components/ui/command';
	import { board } from '$lib/store.svelte';
	import Check from '@lucide/svelte/icons/check';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import type { Snippet } from 'svelte';

	/*
	 * The assignee: a workspace member, or nobody. Only current members are
	 * offered (the server refuses anyone else, T-128); there is no free text.
	 * A ticket that already has a non-member assignee shows it until changed.
	 */
	let {
		value,
		onchange,
		trigger,
		triggerClass = 'inline-flex h-8 w-48 items-center gap-1 rounded-md border border-transparent px-2 text-left hover:border-hairline focus:border-signal focus:outline-none'
	}: {
		value: string | undefined;
		onchange: (principal: string) => void;
		/** Replaces the trigger's content (the phone's field tile, T-166). */
		trigger?: Snippet;
		triggerClass?: string;
	} = $props();

	let open = $state(false);
	function pick(p: string) {
		open = false;
		if (p !== (value ?? '')) onchange(p);
	}
</script>

{#if board.canWrite}
	<Popover.Root bind:open>
		<Popover.Trigger id="assignee" class={triggerClass}>
			{#if trigger}
				{@render trigger()}
			{:else}
				<span class="truncate" class:text-muted-ink={!value}>{value ? board.nameOf(value) : 'Unassigned'}</span>
				{#if value && board.nameOf(value) !== value}<span class="shrink-0 text-[11.5px] text-muted-ink">{value}</span>{/if}
				<ChevronDown class="ml-auto size-3 shrink-0 text-muted-ink" />
			{/if}
		</Popover.Trigger>
		<Popover.Content class="w-60 p-0" align="start">
			<Command.Root>
				<Command.Input placeholder="Find a member" />
				<Command.List>
					<Command.Empty>No member by that name.</Command.Empty>
					{#if board.me && board.members.includes(board.me) && value !== board.me}
						<Command.Item value="__me" onSelect={() => pick(board.me)}>Assign to me</Command.Item>
					{/if}
					<Command.Item value="__unassigned" onSelect={() => pick('')}>
						<Check class="size-3.5 {value ? 'invisible' : ''}" /> Unassigned
					</Command.Item>
					<Command.Separator />
					{#each board.members as m (m)}
						<Command.Item value="{m} {board.nameOf(m)}" onSelect={() => pick(m)}>
							<Check class="size-3.5 shrink-0 {value === m ? '' : 'invisible'}" />
							<span class="truncate" class:text-signal={board.isAgent(m)}>{board.nameOf(m)}</span>
							{#if board.nameOf(m) !== m}<span class="ml-auto truncate text-[11.5px] text-muted-ink">{m}</span>{/if}
						</Command.Item>
					{/each}
				</Command.List>
			</Command.Root>
		</Popover.Content>
	</Popover.Root>
{:else}
	<span id="assignee" class="inline-flex h-8 items-center gap-1 px-2" class:text-muted-ink={!value}
		>{value ? board.nameOf(value) : 'Unassigned'}{#if value && board.nameOf(value) !== value}<span class="text-[11.5px] text-muted-ink">{value}</span>{/if}</span
	>
{/if}
