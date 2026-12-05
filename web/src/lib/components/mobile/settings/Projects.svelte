<!-- Settings → Projects on a phone (T-166): rows; a sheet renames, deletes or creates. -->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import BottomSheet from '../BottomSheet.svelte';
	import Screen from './Screen.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import * as kit from '../kit';

	const counts = $derived.by(() => {
		void board.rev;
		const c = new Map<number, number>();
		for (const t of board.tickets.values()) c.set(t.project, (c.get(t.project) ?? 0) + 1);
		return c;
	});
	const validPrefix = (p: string) => /^[A-Z][A-Z0-9]{0,9}$/.test(p.trim().toUpperCase());

	/** The project being edited (its id), 0 for a new one, null when closed. */
	let editing = $state<number | null>(null);
	let prefix = $state('');
	let name = $state('');
	let confirming = $state(false);
	let busy = $state(false);
	const p = $derived(editing ? board.projectById.get(editing) : undefined);
	const count = $derived(editing ? (counts.get(editing) ?? 0) : 0);
	const dirty = $derived(!p || prefix.trim().toUpperCase() !== p.prefix || name.trim() !== p.name);

	function open(id: number) {
		const x = id ? board.projectById.get(id) : undefined;
		prefix = x?.prefix ?? '';
		name = x?.name ?? '';
		confirming = false;
		editing = id;
	}

	async function save(e: Event) {
		e.preventDefault();
		if (busy || !validPrefix(prefix) || !name.trim()) return;
		busy = true;
		let ok: boolean;
		if (!p) ok = (await board.createProject(prefix.trim().toUpperCase(), name)) !== null;
		else {
			const patch: { prefix?: string; name?: string } = {};
			if (prefix.trim().toUpperCase() !== p.prefix) patch.prefix = prefix;
			if (name.trim() !== p.name) patch.name = name;
			ok = await board.updateProject(p.id, patch);
		}
		busy = false;
		if (ok) editing = null;
	}

	async function remove() {
		if (!p || busy) return;
		busy = true;
		const ok = await board.deleteProject(p.id);
		busy = false;
		if (ok) editing = null;
	}
</script>

<Screen title="Projects" intro="A project owns a ticket id prefix. Once it has tickets the prefix is fixed; the name can always change.">
	{#snippet action()}
		{#if board.isAdmin}<button class={kit.action} onclick={() => open(0)}>New project</button>{/if}
	{/snippet}
	<div class={kit.rows}>
		{#each board.projects as x (x.id)}
			{@const c = counts.get(x.id) ?? 0}
			<button class={kit.row} disabled={!board.isAdmin} onclick={() => open(x.id)} aria-label="Project {x.prefix}, {x.name}">
				<span class="flex min-w-0 flex-1 flex-col">
					<span class="font-mono font-semibold">{x.prefix}</span>
					<span class="truncate text-[14px] text-muted-ink">{x.name}, {c.toLocaleString()} {c === 1 ? 'ticket' : 'tickets'}</span>
				</span>
				{#if c > 0}<span class="rounded-md bg-muted px-2 py-0.5 text-[13px] text-muted-ink">prefix fixed</span>{/if}
				{#if board.isAdmin}<ChevronRight class="size-4 shrink-0 text-muted-ink" />{/if}
			</button>
		{/each}
	</div>
	{#if !board.isAdmin}<p class="mt-3 {kit.hint}">Only an admin can change projects.</p>{/if}
</Screen>

<BottomSheet open={editing !== null} onclose={() => (editing = null)} label={p ? p.prefix : 'New project'} title={p ? p.prefix : 'New project'}>
	{#if confirming && p}
		<p class="mt-3 {kit.warn}"><strong class="font-semibold">Delete {p.prefix}?</strong> It has no tickets, so nothing else changes. This can’t be undone.</p>
		<div class="mt-4 flex flex-col gap-2.5">
			<button class={kit.danger} disabled={busy} onclick={remove}>Delete project</button>
			<button class={kit.secondary} onclick={() => (confirming = false)}>Back</button>
		</div>
	{:else}
		<form class="mt-4 flex flex-col gap-4" onsubmit={save}>
			<label class={kit.field}>
				Prefix
				<input bind:value={prefix} maxlength={10} disabled={count > 0} autocapitalize="characters" class="{kit.input} font-mono uppercase" />
				<span class={kit.hint}>{count > 0 ? 'Fixed: the project has tickets.' : 'A letter, then letters or digits.'}</span>
			</label>
			<label class={kit.field}>
				Name
				<input bind:value={name} maxlength={64} class={kit.input} />
			</label>
			<button type="submit" class={kit.primary} disabled={busy || !dirty || !validPrefix(prefix) || !name.trim()}>{p ? 'Save' : 'Create project'}</button>
			{#if p}
				<button type="button" class={kit.secondary + ' text-destructive'} disabled={count > 0 || board.projects.length === 1} onclick={() => (confirming = true)}>Delete project</button>
				{#if count > 0 || board.projects.length === 1}
					<p class={kit.hint}>{count > 0 ? 'A project with tickets stays; cancel them instead.' : 'The only project stays.'}</p>
				{/if}
			{/if}
		</form>
	{/if}
</BottomSheet>
