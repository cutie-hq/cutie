<script lang="ts">
	import { untrack } from 'svelte';
	import * as Dialog from '$lib/components/ui/dialog';
	import * as Select from '$lib/components/ui/select';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Textarea } from '$lib/components/ui/textarea';
	import { board } from '$lib/store.svelte';
	import { drafts, NEW_TICKET } from '$lib/drafts.svelte';
	import { unkept, when } from '$lib/stash';
	import { bodyTooBig, BODY_LIMIT_HINT } from '$lib/limits';
	import { PRIORITIES, statusLabel, type Priority } from '$lib/types';
	import LabelPicker from './LabelPicker.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import X from '@lucide/svelte/icons/x';
	import { phone } from '$lib/phone.svelte';
	import BottomSheet from './mobile/BottomSheet.svelte';

	let project = $state('');
	let title = $state('');
	let body = $state('');
	let status = $state('1');
	let priority = $state<Priority>(2);
	let labels = $state<string[]>([]);
	let another = $state(false);
	let saving = $state(false);
	/** The last Create was refused: the body is over the server's limit. */
	let overLimit = $state(false);

	const st = $derived(board.statusById.get(Number(status)));
	const proj = $derived(board.projectById.get(Number(project)));
	const hasText = $derived(!!(title.trim() || body.trim()));

	/*
	 * The form is a draft, kept in this browser while its title or body holds
	 * text: it survives closing the dialog and a reload, until Create or
	 * Discard. `last` is what was stored, so opening alone doesn't rewrite it.
	 */
	let restoredAt = $state(0);
	let last = '';
	const form = () => ({ project, title, body, status, priority, labels: [...labels] });

	// Each time it opens: a draft's project, else the one in view, else the
	// first. Only on open: a project change while it is open must not swap the
	// one the user chose.
	$effect(() => {
		if (!board.creating) return;
		untrack(() => {
			if (!hasText) {
				const r = drafts.takeNewTicket();
				if (r && restore(r)) return;
			}
			if (!hasText || !board.projectById.has(Number(project))) project = String(board.currentProject ?? board.projects[0]?.id ?? '');
		});
	});

	$effect(() => {
		const data = form();
		if (!board.creating) return;
		const json = JSON.stringify(data);
		if (json === last) return;
		last = json;
		untrack(() => drafts.setNewTicket(data));
	});

	/** Fill the form from a stored draft; whatever no longer exists falls back to the defaults. */
	function restore(r: Record<string, unknown>): boolean {
		if (typeof r.title !== 'string' || typeof r.body !== 'string') return false;
		title = r.title;
		body = r.body;
		const p = String(r.project);
		project = board.projectById.has(Number(p)) ? p : String(board.currentProject ?? board.projects[0]?.id ?? '');
		if (board.statusById.has(Number(r.status))) status = String(r.status);
		if (PRIORITIES.includes(r.priority as Priority)) priority = r.priority as Priority;
		if (Array.isArray(r.labels)) labels = r.labels.filter((l): l is string => typeof l === 'string');
		restoredAt = typeof r.at === 'number' ? r.at : 0;
		last = JSON.stringify(form());
		return true;
	}

	function discard() {
		title = '';
		body = '';
		labels = [];
		priority = 2;
		status = '1';
		restoredAt = 0;
		overLimit = false;
		drafts.setNewTicket(form());
	}

	async function submit(e: Event | null = null) {
		e?.preventDefault();
		if (!title.trim() || saving) return;
		// Measured on submit only, never per keystroke; refused before the create renders it.
		overLimit = bodyTooBig(body);
		if (overLimit) return;
		saving = true;
		const t = await board.create({ project: Number(project), title, body, status_id: Number(status), priority, labels });
		saving = false;
		if (!t) return;
		title = '';
		body = '';
		restoredAt = 0;
		drafts.setNewTicket(form());
		if (!another) board.creating = false;
	}
</script>

<!-- On a phone (T-166): a full-height sheet where the description, the spec agents read, takes the room. -->
{#if phone.current}
	<BottomSheet bind:open={board.creating} label="Create ticket" title="Create ticket" bare autofocus class="h-[calc(100dvh-24px)]">
		<form id="create-ticket" class="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-5 pt-3 pb-3" onsubmit={submit}>
			<Input bind:value={title} placeholder="Title" aria-label="Title" class="h-11 text-[16px]" />
			{@render description(6, 'min-h-[180px] flex-1 resize-none text-[16px]', 'Description: what done looks like. Agents read it as their spec.')}
			{#if overLimit}<p class="-mt-1.5 text-[12px] text-destructive" role="alert">{BODY_LIMIT_HINT}</p>{/if}
			<div class="grid shrink-0 grid-cols-2 gap-2 [&>*:only-child]:col-span-2">
				{@render projectField('w-full')}
				{@render statusField('w-full')}
			</div>
			{@render priorityField('flex shrink-0 [&>button]:flex-1 [&>button]:justify-center')}
			{@render labelsField()}
		</form>
		<div class="shrink-0 border-t border-hairline bg-surface px-4 pt-2.5 pb-[max(16px,env(safe-area-inset-bottom))]">
			<div class="mb-2 flex flex-wrap items-center gap-2">
				<label class="mr-auto inline-flex items-center gap-2 text-[14px] text-muted-ink">
					<input type="checkbox" bind:checked={another} class="accent-[var(--signal)]" /> Create another
				</label>
				{@render draftState()}
			</div>
			<button
				type="submit"
				form="create-ticket"
				class="h-[50px] w-full rounded-xl bg-primary text-[16px] font-semibold text-primary-foreground disabled:opacity-50"
				disabled={!title.trim() || saving}>Create ticket</button
			>
		</div>
	</BottomSheet>
{:else}
	<Dialog.Root bind:open={board.creating}>
		<Dialog.Content class="sm:max-w-[720px]">
			<Dialog.Header>
				<Dialog.Title>Create ticket</Dialog.Title>
				<Dialog.Description>Agents read the description as their spec, so say what done looks like.</Dialog.Description>
			</Dialog.Header>
			<form class="flex min-w-0 flex-col gap-3" onsubmit={submit}>
				<Input bind:value={title} placeholder="Title" aria-label="Title" autofocus />
				{@render description(10, 'min-h-60 max-h-[60vh]', 'Description')}
				{#if overLimit}<p class="-mt-1.5 text-[12px] text-destructive" role="alert">{BODY_LIMIT_HINT}</p>{/if}
				<div class="flex flex-wrap items-center gap-2">
					{@render projectField('w-44')}
					{@render statusField('w-40')}
					{@render priorityField('inline-flex')}
				</div>
				{@render labelsField()}
				<Dialog.Footer class="mt-2 items-center">
					<label class="mr-auto inline-flex items-center gap-2 text-[12.5px] text-muted-ink">
						<input type="checkbox" bind:checked={another} class="accent-[var(--signal)]" /> Create another
					</label>
					{@render draftState()}
					<Button type="submit" disabled={!title.trim() || saving}>Create ticket</Button>
				</Dialog.Footer>
			</form>
		</Dialog.Content>
	</Dialog.Root>
{/if}

{#snippet projectField(cls: string)}
	{#if board.projects.length > 1}
		<Select.Root type="single" bind:value={project}>
			<Select.Trigger size="sm" class={cls} aria-label="Project">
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
{/snippet}

{#snippet statusField(cls: string)}
	<Select.Root type="single" bind:value={status}>
		<Select.Trigger size="sm" class={cls} aria-label="Status">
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
{/snippet}

{#snippet priorityField(cls: string)}
	<div class="{cls} h-8 rounded-md border border-hairline p-0.5 brut:p-0" role="radiogroup" aria-label="Priority">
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
{/snippet}

{#snippet labelsField()}
	<div class="flex flex-wrap items-center gap-1">
		{#each labels as l (l)}
			<span class="inline-flex h-6 items-center gap-1 rounded-full brut:rounded-none bg-muted pr-1 pl-2 text-[12px]">
				{l}
				<button type="button" class="rounded-full p-0.5 text-muted-ink hover:text-ink" onclick={() => (labels = labels.filter((x) => x !== l))} aria-label="Remove {l}">
					<X class="size-3" />
				</button>
			</span>
		{/each}
		<LabelPicker value={labels} onchange={(v) => (labels = v)} />
	</div>
{/snippet}

{#snippet draftState()}
	{#if hasText}
		{#if unkept.get(NEW_TICKET)}<span class="text-[12px] text-expiring"
				>{unkept.get(NEW_TICKET) === 'too-big' ? 'Too large to keep across a reload' : 'Browser storage unavailable: lost on reload'}</span
			>{:else if restoredAt}<span class="text-[12px] text-muted-ink">Draft from {when(restoredAt)}</span>{/if}
		<Button type="button" variant="outline" onclick={discard}>Discard draft</Button>
	{/if}
{/snippet}

{#snippet description(rows: number, cls: string, placeholder: string)}
	<Textarea
		bind:value={body}
		{rows}
		class={cls}
		{placeholder}
		aria-label="Description"
		onkeydown={(e) => {
			if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) submit();
		}}
	/>
{/snippet}
