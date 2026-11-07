<script lang="ts">
	import * as Popover from '$lib/components/ui/popover';
	import * as Command from '$lib/components/ui/command';
	import { board } from '$lib/store.svelte';
	import Plus from '@lucide/svelte/icons/plus';
	import Check from '@lucide/svelte/icons/check';

	let { value, onchange }: { value: string[]; onchange: (names: string[]) => void } = $props();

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
	<Popover.Trigger
		class="inline-flex h-6 items-center gap-1 rounded-full border border-dashed border-hairline px-2 text-[12px] text-muted-ink hover:border-muted-ink hover:text-ink"
	>
		<Plus class="size-3" /> Label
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
						</Command.Item>
					{/each}
				</Command.Group>
			</Command.List>
		</Command.Root>
	</Popover.Content>
</Popover.Root>
