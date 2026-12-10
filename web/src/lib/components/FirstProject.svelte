<script lang="ts">
	// Shown instead of the views while the workspace has no projects: a ticket
	// needs one, and there is no default prefix to fall back on.
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { board } from '$lib/store.svelte';

	let prefix = $state('');
	let name = $state('');
	let saving = $state(false);
	const p = $derived(prefix.trim().toUpperCase());
	const valid = $derived(/^[A-Z][A-Z0-9]{0,9}$/.test(p) && name.trim() !== '');

	async function submit(e: Event) {
		e.preventDefault();
		if (!valid || saving) return;
		saving = true;
		const made = await board.createProject(p, name);
		saving = false;
		if (made) board.showProject(null);
	}
</script>

<div class="flex h-full items-start justify-center overflow-y-auto px-4 pt-[12vh] pb-16">
	<div class="w-full max-w-[460px] rounded-lg border-(length:--edge) border-hairline bg-surface shadow-lift p-6">
		{#if board.isAdmin}
			<h2 class="text-[17px] font-semibold">Create your first project</h2>
			<p class="mt-1.5 text-muted-ink">
				A project owns a ticket id prefix: with <code>AUTH</code>, tickets are AUTH-1, AUTH-2, ... Choose it with care: once a
				project has tickets, its prefix is fixed.
			</p>
			<form class="mt-4 flex flex-col gap-3" onsubmit={submit}>
				<label class="flex flex-col gap-1">
					<span class="text-[12.5px] font-medium">Prefix</span>
					<Input bind:value={prefix} placeholder="AUTH" maxlength={10} class="font-mono uppercase" aria-describedby="prefix-help" autofocus />
					<span id="prefix-help" class="text-[12px] text-muted-ink">A letter, then letters or digits; at most 10.</span>
				</label>
				<label class="flex flex-col gap-1">
					<span class="text-[12.5px] font-medium">Name</span>
					<Input bind:value={name} placeholder="Auth service" maxlength={64} />
				</label>
				<Button type="submit" class="mt-1 self-start" disabled={!valid || saving}>Create project</Button>
			</form>
		{:else}
			<h2 class="text-[17px] font-semibold">No projects yet</h2>
			<p class="mt-1.5 text-muted-ink">
				Tickets belong to a project, which sets their id prefix. An admin needs to create one before tickets can be added, in
				Settings or with <code>qt project add PREFIX "Name"</code>.
			</p>
		{/if}
	</div>
</div>
