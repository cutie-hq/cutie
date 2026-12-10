<!--
	Add or edit a webhook (T-166): where it sends, which event groups, one
	project or all, and members whose own changes are left out. Ticket ids
	and `since` stay API-only. The URL is never shown again after it is set
	(only its host), so editing leaves it blank to keep it.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import type { Hook, HookFilter } from '$lib/types';
	import { EVENT_GROUPS, groupsOf } from './hooks';
	import * as kit from '$lib/components/mobile/kit';

	let {
		hook,
		busy = false,
		onsubmit
	}: { hook?: Hook; busy?: boolean; onsubmit: (v: { url?: string; filter: HookFilter }) => void } = $props();

	// The form edits a copy: it opens once per hook.
	// svelte-ignore state_referenced_locally
	const start = hook?.filter;
	let url = $state('');
	let picked = $state(new Set(groupsOf(start)));
	let project = $state(start?.project ?? '');
	let exclude = $state((start?.exclude_actors ?? []).join(', '));
	// Types the groups don't cover (set through the API) are kept as they are.
	const otherTypes = (start?.types ?? []).filter((t) => !EVENT_GROUPS.some((g) => (g.types as readonly string[]).includes(t)));

	const validUrl = $derived.by(() => {
		if (!url.trim()) return !!hook;
		try {
			const u = new URL(url.trim());
			return u.protocol === 'https:' || u.protocol === 'http:';
		} catch {
			return false;
		}
	});
	const lostEvents = $derived(!!project && (picked.has('setup') || picked.has('members') || picked.size === 0));

	function toggle(k: string) {
		const next = new Set(picked);
		if (next.has(k)) next.delete(k);
		else next.add(k);
		picked = next;
	}

	function submit(e: Event) {
		e.preventDefault();
		if (busy || !validUrl) return;
		const types = [...EVENT_GROUPS.filter((g) => picked.has(g.key)).flatMap((g) => g.types), ...otherTypes];
		const actors = exclude
			.split(',')
			.map((x) => x.trim())
			.filter(Boolean);
		const filter: HookFilter = {};
		if (types.length) filter.types = types;
		if (project) filter.project = project;
		if (actors.length) filter.exclude_actors = actors;
		if (start?.ids?.length) filter.ids = start.ids;
		onsubmit({ url: url.trim() || undefined, filter });
	}
</script>

<form class="flex flex-col gap-4" onsubmit={submit}>
	<label class={kit.field}>
		Send events to
		<input
			bind:value={url}
			type="url"
			inputmode="url"
			autocapitalize="none"
			autocomplete="off"
			placeholder={hook ? `Keep sending to ${hook.dest}` : 'https://example.com/cutie'}
			class={kit.input}
		/>
		<span class={kit.hint}>
			{hook ? 'Leave it empty to keep the URL. ' : ''}Public addresses only. The URL is never shown again, only its host.
		</span>
	</label>

	<div role="group" aria-labelledby="hook-ev">
		<span id="hook-ev" class="mb-1.5 block text-[15px] font-medium">Events</span>
		<div class="flex flex-wrap gap-2">
			{#each EVENT_GROUPS as g (g.key)}
				<button
					type="button"
					aria-pressed={picked.has(g.key)}
					class="h-9 rounded-full brut:rounded-none border border-hairline bg-surface px-3 text-[15px] aria-pressed:border-signal aria-pressed:bg-signal-wash aria-pressed:font-semibold aria-pressed:text-signal"
					onclick={() => toggle(g.key)}>{g.label}</button
				>
			{/each}
		</div>
		<span class="mt-1.5 block {kit.hint}">None picked sends every event.</span>
	</div>

	<label class={kit.field}>
		Project
		<select bind:value={project} class={kit.input}>
			<option value="">All projects</option>
			{#each board.projects as p (p.id)}<option value={p.prefix}>{p.prefix}, {p.name}</option>{/each}
		</select>
		{#if lostEvents}
			<span class={kit.hint}>Board setup and member events belong to no project, so a hook for one project never sends them.</span>
		{/if}
	</label>

	<label class={kit.field}>
		Leave out what these do
		<input bind:value={exclude} autocapitalize="none" autocomplete="off" placeholder="triage-bot" class={kit.input} />
		<span class={kit.hint}>Members, comma separated. Stops a bot hearing its own changes.</span>
	</label>

	<button type="submit" class={kit.primary} disabled={busy || !validUrl}>{hook ? 'Save' : 'Add webhook'}</button>
</form>
