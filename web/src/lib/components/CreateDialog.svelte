<script lang="ts">
	import { untrack } from 'svelte';
	import * as Dialog from '$lib/components/ui/dialog';
	import * as Select from '$lib/components/ui/select';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Textarea } from '$lib/components/ui/textarea';
	import { board } from '$lib/store.svelte';
	import { PRIORITIES, statusLabel, type Priority } from '$lib/types';
	import LabelPicker from './LabelPicker.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import X from '@lucide/svelte/icons/x';

	let project = $state('');
	let title = $state('');
	let body = $state('');
	let status = $state('1');
	let priority = $state<Priority>(2);
	let labels = $state<string[]>([]);
	let another = $state(false);
	let saving = $state(false);

	const st = $derived(board.statusById.get(Number(status)));
	const proj = $derived(board.projectById.get(Number(project)));
	// Each time it opens: the project in view, else the first. Only on open: a
	// project change while it is open must not swap the one the user chose.
	$effect(() => {
		if (board.creating) untrack(() => (project = String(board.currentProject ?? board.projects[0]?.id ?? '')));
	});

	async function submit(e: Event | null = null) {
		e?.preventDefault();
		if (!title.trim() || saving) return;
		saving = true;
		const t = await board.create({ project: Number(project), title, body, status_id: Number(status), priority, labels });
		saving = false;
		if (!t) return;
		title = '';
		body = '';
		if (!another) board.creating = false;
	}
</script>

<Dialog.Root bind:open={board.creating}>
	<Dialog.Content class="sm:max-w-[560px]">
		<Dialog.Header>
			<Dialog.Title>New ticket</Dialog.Title>
			<Dialog.Description>Agents read the description as their spec, so say what done looks like.</Dialog.Description>
		</Dialog.Header>
		<form class="flex flex-col gap-3" onsubmit={submit}>
			<Input bind:value={title} placeholder="Title" aria-label="Title" autofocus />
			<Textarea
				bind:value={body}
				rows={5}
				placeholder="Description"
				aria-label="Description"
				onkeydown={(e) => {
					if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) submit();
				}}
			/>
			<div class="flex flex-wrap items-center gap-2">
				{#if board.projects.length > 1}
					<Select.Root type="single" bind:value={project}>
						<Select.Trigger size="sm" class="w-44" aria-label="Project">
							<span class="truncate"><span class="font-mono text-[11.5px] text-muted-ink">{proj?.prefix}</span> {proj?.name ?? ''}</span>
						</Select.Trigger>
						<Select.Content>
							{#each board.projects as p (p.id)}
								<Select.Item value={String(p.id)} label="{p.prefix} {p.name}">
									<span class="font-mono text-[11.5px] text-muted-ink">{p.prefix}</span> {p.name}
								</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				{/if}
				<Select.Root type="single" bind:value={status}>
					<Select.Trigger size="sm" class="w-40" aria-label="Status">
						<span class="flex items-center gap-2">
							<span class="size-2 rounded-full" style:background="var(--cat-{st?.category})"></span>
							{st ? statusLabel(st) : ''}
						</span>
					</Select.Trigger>
					<Select.Content>
						{#each board.ordered as s (s.id)}
							<Select.Item value={String(s.id)} label={statusLabel(s)}>{statusLabel(s)}</Select.Item>
						{/each}
					</Select.Content>
				</Select.Root>
				<div class="inline-flex h-8 rounded-md border border-hairline p-0.5" role="radiogroup" aria-label="Priority">
					{#each PRIORITIES as p (p)}
						<button
							type="button"
							role="radio"
							aria-checked={priority === p}
							onclick={() => (priority = p)}
							class="inline-flex items-center gap-1 rounded px-2 text-[12px] text-muted-ink hover:text-ink"
							class:!bg-ink={priority === p}
							class:!text-surface={priority === p}
						>
							<PriorityGlyph {p} />P{p}
						</button>
					{/each}
				</div>
			</div>
			<div class="flex flex-wrap items-center gap-1">
				{#each labels as l (l)}
					<span class="inline-flex h-6 items-center gap-1 rounded-full bg-muted pr-1 pl-2 text-[12px]">
						{l}
						<button type="button" class="rounded-full p-0.5 text-muted-ink hover:text-ink" onclick={() => (labels = labels.filter((x) => x !== l))} aria-label="Remove {l}">
							<X class="size-3" />
						</button>
					</span>
				{/each}
				<LabelPicker value={labels} onchange={(v) => (labels = v)} />
			</div>
			<Dialog.Footer class="mt-2 items-center">
				<label class="mr-auto inline-flex items-center gap-2 text-[12.5px] text-muted-ink">
					<input type="checkbox" bind:checked={another} class="accent-[var(--signal)]" /> Create another
				</label>
				<Button type="submit" disabled={!title.trim() || saving}>Create ticket</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
