<script lang="ts">
	import type { Snippet } from 'svelte';
	import * as Popover from '$lib/components/ui/popover';
	import * as Command from '$lib/components/ui/command';
	import { board } from '$lib/store.svelte';
	import Plus from '@lucide/svelte/icons/plus';
	import Check from '@lucide/svelte/icons/check';
	import Pin from '@lucide/svelte/icons/pin';
	import { pins } from '$lib/pins.svelte';

	/** pinnable: each label gets a pin toggle (your quick filters, kept in this browser). */
	let {
		value,
		onchange,
		pinnable = false,
		trigger,
		triggerClass = 'inline-flex h-6 items-center gap-1 rounded-full brut:rounded-none border border-dashed border-hairline px-2 text-[12px] text-muted-ink hover:border-muted-ink hover:text-ink'
	}: {
		value: string[];
		onchange: (names: string[]) => void;
		pinnable?: boolean;
		/** Replaces the trigger's content (the phone's field tile, T-166). */
		trigger?: Snippet;
		triggerClass?: string;
	} = $props();

	let open = $state(false);
	let q = $state('');
	const norm = $derived(q.trim().toLowerCase());
	const isNew = $derived(norm !== '' && !board.labelByName.has(norm));

	function toggle(name: string) {
		onchange(value.includes(name) ? value.filter((v) => v !== name) : [...value, name].sort());
		q = '';
	}
</script>

<Popover.Root bind:open>
	<Popover.Trigger class={triggerClass}>
		{#if trigger}{@render trigger()}{:else}<Plus class="size-3" /> Label{/if}
	</Popover.Trigger>
	<Popover.Content class="w-64 p-0" align="start">
		<Command.Root>
			<Command.Input placeholder="Find or create a label" bind:value={q} />
			<Command.List>
				<Command.Empty>No labels yet.</Command.Empty>
				{#if isNew}
					<Command.Group>
						<Command.Item value="__create {norm}" onSelect={() => toggle(norm)}>
							<Plus class="size-3.5" /> Create “{norm}”
						</Command.Item>
					</Command.Group>
				{/if}
				<Command.Group>
					{#each board.labels as l (l.id)}
						<Command.Item value={l.name} onSelect={() => toggle(l.name)}>
							<Check class="size-3.5 {value.includes(l.name) ? '' : 'invisible'}" />
							{l.name}
							{#if pinnable}
								{@const pinned = pins.has(l.name)}
								<!-- Inside the item so it filters with it; neither its click nor its Enter (which the list
								     would turn into a click on the highlighted item) may toggle the label on the ticket. -->
								<button
									type="button"
									class="ml-auto -my-1 rounded p-1 hover:bg-accent hover:text-ink {pinned
										? 'text-ink'
										: 'text-muted-ink opacity-0 group-hover/command-item:opacity-100 group-data-selected/command-item:opacity-100 focus-visible:opacity-100'}"
									aria-label="{pinned ? 'Unpin' : 'Pin'} {l.name}"
									aria-pressed={pinned}
									title={pinned ? 'Unpin: stop showing it as a quick filter' : 'Pin as a quick filter (yours, this browser)'}
									onkeydown={(e) => {
										if (e.key === 'Enter') e.stopPropagation();
									}}
									onclick={(e) => {
										e.stopPropagation();
										pins.toggle(l.name);
									}}><Pin class="size-3.5 {pinned ? 'fill-current' : ''}" /></button
								>
							{/if}
						</Command.Item>
					{/each}
				</Command.Group>
			</Command.List>
		</Command.Root>
	</Popover.Content>
</Popover.Root>
