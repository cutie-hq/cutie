<script lang="ts">
	import { untrack } from 'svelte';
	import { Button } from '$lib/components/ui/button';
	import ConfirmDialog from '$lib/components/ConfirmDialog.svelte';
	import { board } from '$lib/store.svelte';
	import { CATEGORY_ORDER, type Category, type Status } from '$lib/types';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import Trash from '@lucide/svelte/icons/trash-2';
	import Plus from '@lucide/svelte/icons/plus';
	import Pin from '@lucide/svelte/icons/pin';
	import { pins } from '$lib/pins.svelte';
	import Tokens from '$lib/components/settings/Tokens.svelte';
	import People from '$lib/components/settings/People.svelte';
	import Sessions from '$lib/components/settings/Sessions.svelte';
	import CIPolicies from '$lib/components/settings/CIPolicies.svelte';
	import Hooks from '$lib/components/settings/Hooks.svelte';
	import Audit from '$lib/components/settings/Audit.svelte';
	import { phone } from '$lib/phone.svelte';
	import PhoneSettings from '$lib/components/mobile/settings/PhoneSettings.svelte';
	import { demo } from '$lib/demo';

	const clone = () => board.ordered.map((s) => ({ ...s }));
	/** Bumped when a revoke or removal can end other tokens and sessions, so those sections reload. */
	let authRev = $state(0);
	let rows = $state<Status[]>(clone());
	let saving = $state(false);
	const shape = (xs: Status[]) =>
		JSON.stringify(xs.map((s) => [s.id, s.name.trim(), s.category, !!s.satisfies_deps]));
	const dirty = $derived(shape(rows) !== shape(board.ordered));

	const catHelp: Record<Category, string> = {
		todo: 'Waiting. Agents claim from here.',
		active: 'Being worked on.',
		done: 'Finished. Unblocks dependents.',
		cancelled: 'Dropped. Also unblocks dependents.'
	};

	function move(i: number, d: number) {
		const j = i + d;
		if (j < 0 || j >= rows.length) return;
		[rows[i], rows[j]] = [rows[j], rows[i]];
	}

	async function save() {
		saving = true;
		// Position is the order within each category, as the engine expects.
		const per = new Map<Category, number>();
		const next = rows.map((s) => {
			const p = per.get(s.category) ?? 0;
			per.set(s.category, p + 1);
			return { ...s, position: p };
		});
		if (await board.saveStatuses(next)) rows = clone();
		saving = false;
	}

	// ── projects: each row saves on its own (create, rename, delete) ──
	const projectDrafts = () => board.projects.map((p) => ({ id: p.id, prefix: p.prefix, name: p.name }));
	let projectRows = $state(projectDrafts());
	let prevProjects = projectDrafts();
	// Follow the server (another admin's change, or our own save) without losing an edit in progress.
	$effect(() => {
		const next = projectDrafts();
		untrack(() => {
			const edits = new Map(projectRows.map((r) => [r.id, r]));
			const before = new Map(prevProjects.map((p) => [p.id, p]));
			// A row whose draft differs from what the server had is mid-edit: keep the draft.
			projectRows = next.map((r) => {
				const e = edits.get(r.id);
				const was = before.get(r.id);
				return e && was && (e.prefix !== was.prefix || e.name !== was.name) ? { ...r, prefix: e.prefix, name: e.name } : r;
			});
			prevProjects = next;
		});
	});
	let newPrefix = $state('');
	let newName = $state('');
	let confirmDelete = $state<number | null>(null);
	let confirmOpen = $state(false);
	const projectCounts = $derived.by(() => {
		void board.rev;
		const c = new Map<number, number>();
		for (const t of board.tickets.values()) c.set(t.project, (c.get(t.project) ?? 0) + 1);
		return c;
	});
	const validPrefix = (p: string) => /^[A-Z][A-Z0-9]{0,9}$/.test(p.trim().toUpperCase());
	const projectDirty = (r: { id: number; prefix: string; name: string }) => {
		const p = board.projectById.get(r.id);
		return !!p && (r.prefix.trim().toUpperCase() !== p.prefix || r.name.trim() !== p.name);
	};
	async function saveProject(r: { id: number; prefix: string; name: string }) {
		const p = board.projectById.get(r.id);
		if (!p) return;
		const patch: { prefix?: string; name?: string } = {};
		if (r.prefix.trim().toUpperCase() !== p.prefix) patch.prefix = r.prefix;
		if (r.name.trim() !== p.name) patch.name = r.name;
		const ok = await board.updateProject(r.id, patch);
		// Show what the server holds: the saved values (normalised), or the old ones.
		const now = board.projectById.get(r.id) ?? p;
		r.prefix = ok ? now.prefix : p.prefix;
		r.name = ok ? now.name : p.name;
	}
	async function addProject(e: Event) {
		e.preventDefault();
		if (!validPrefix(newPrefix) || !newName.trim()) return;
		if (await board.createProject(newPrefix.trim().toUpperCase(), newName)) {
			newPrefix = '';
			newName = '';
		}
	}

	// Every project's: a status in use anywhere can't be removed.
	const statusCounts = $derived.by(() => {
		void board.rev;
		const c = new Map<number, number>();
		for (const t of board.tickets.values()) c.set(t.status_id, (c.get(t.status_id) ?? 0) + 1);
		return c;
	});

	// Pins whose label isn't in this workspace: listed after the labels so they can be unpinned.
	const missingPins = $derived(pins.names.filter((n) => !board.labelByName.has(n)));

	const labelCounts = $derived.by(() => {
		void board.rev;
		const c = new Map<number, number>();
		for (const t of board.tickets.values()) for (const l of t.labels ?? []) c.set(l, (c.get(l) ?? 0) + 1);
		return c;
	});
</script>

<svelte:head><title>Settings · cutie</title></svelte:head>

{#if phone.current}
	<PhoneSettings {authRev} onchange={() => authRev++} />
{:else}
	<div class="h-full overflow-y-auto px-4 pb-16">
		<div class="max-w-[760px]">
			<section id="projects" class="mt-2 scroll-mt-4 rounded-lg border border-hairline bg-surface">
				<header class="border-b border-hairline px-5 py-4">
					<h2 class="text-[15px] font-semibold">Projects</h2>
					<p class="mt-1 max-w-[62ch] text-muted-ink">
						A project owns a ticket id prefix and numbers its own tickets (AUTH-1, AUTH-2, ...). Once a project has tickets its
						prefix is fixed, because ids are never reused or renamed; its name can always change.
					</p>
				</header>
				{#if projectRows.length}
					<div class="overflow-x-auto">
						<table class="w-full min-w-[520px] text-left">
							<thead class="text-[12px] text-muted-ink">
								<tr class="border-b border-hairline">
									<th class="w-36 px-5 py-2 font-medium">Prefix</th>
									<th class="px-2 py-2 font-medium">Name</th>
									<th class="px-2 py-2 text-right font-medium">Tickets</th>
									<th class="w-36 px-5"></th>
								</tr>
							</thead>
							<tbody>
								{#each projectRows as r (r.id)}
									{@const count = projectCounts.get(r.id) ?? 0}
									<tr class="border-b border-hairline/70 last:border-0">
										<td class="px-5 py-1.5">
											<input
												bind:value={r.prefix}
												disabled={!board.isAdmin || count > 0}
												maxlength={10}
												title={count > 0 ? 'Fixed: the project has tickets' : 'A letter, then letters or digits'}
												class="h-8 w-24 rounded-md border border-transparent bg-transparent px-2 font-mono uppercase hover:border-hairline focus:border-signal focus:outline-none disabled:hover:border-transparent"
												aria-label="Prefix of {r.name}"
											/>
										</td>
										<td class="px-2 py-1.5">
											<input
												bind:value={r.name}
												disabled={!board.isAdmin}
												maxlength={64}
												class="h-8 w-full rounded-md border border-transparent bg-transparent px-2 hover:border-hairline focus:border-signal focus:outline-none disabled:hover:border-transparent"
												aria-label="Name of {r.prefix}"
											/>
										</td>
										<td class="tnum px-2 py-1.5 text-right text-muted-ink">{count.toLocaleString()}</td>
										<td class="px-5 py-1.5 text-right whitespace-nowrap">
											{#if board.isAdmin}
												{#if projectDirty(r)}
													<Button size="sm" variant="ghost" disabled={!validPrefix(r.prefix) || !r.name.trim()} onclick={() => saveProject(r)}>Save</Button>
												{/if}
												<button
													class="rounded p-1 text-muted-ink hover:bg-accent hover:text-destructive disabled:opacity-30 disabled:hover:bg-transparent"
													disabled={count > 0 || projectRows.length === 1}
													title={count > 0 ? 'A project with tickets stays; cancel them instead' : projectRows.length === 1 ? 'The only project stays' : 'Delete project'}
													onclick={() => ((confirmDelete = r.id), (confirmOpen = true))}
													aria-label="Delete {r.prefix}"><Trash class="size-3.5" /></button
												>
											{/if}
										</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
				<footer class="border-t border-hairline px-5 py-3" class:border-t-0={!projectRows.length}>
					{#if !board.isAdmin}
						<p class="text-[12.5px] text-muted-ink">Only an admin token can change projects.</p>
					{:else}
						<form class="flex flex-wrap items-center gap-2" onsubmit={addProject}>
							<input bind:value={newPrefix} placeholder="PREFIX" maxlength={10} class="h-8 w-28 rounded-md border border-hairline bg-surface px-2 font-mono uppercase focus:border-signal focus:outline-none" aria-label="New project's prefix" />
							<input bind:value={newName} placeholder="Name" maxlength={64} class="h-8 w-56 rounded-md border border-hairline bg-surface px-2 focus:border-signal focus:outline-none" aria-label="New project's name" />
							<Button type="submit" variant="ghost" size="sm" disabled={!validPrefix(newPrefix) || !newName.trim()}>
								<Plus class="size-4" /> Create project
							</Button>
						</form>
					{/if}
				</footer>
			</section>

			<section class="mt-4 rounded-lg border border-hairline bg-surface">
				<header class="border-b border-hairline px-5 py-4">
					<h2 class="text-[15px] font-semibold">Statuses</h2>
					<p class="mt-1 max-w-[62ch] text-muted-ink">
						Every status is a queue agents can claim from. Its category decides what the system does with it; the order
						here is the board’s column order.
					</p>
				</header>
				<div class="overflow-x-auto">
					<table class="w-full min-w-[620px] text-left">
						<thead class="text-[12px] text-muted-ink">
							<tr class="border-b border-hairline">
								<th class="w-16 px-5 py-2 font-medium">Order</th>
								<th class="px-2 py-2 font-medium">Name</th>
								<th class="px-2 py-2 font-medium">Category</th>
								<th class="px-2 py-2 font-medium" title="Dependents can start once a ticket reaches this status">Unblocks</th>
								<th class="px-2 py-2 text-right font-medium">Tickets</th>
								<th class="w-12 px-5"></th>
							</tr>
						</thead>
						<tbody>
							{#each rows as s, i (s.id || `new-${i}`)}
								{@const count = s.id ? (statusCounts.get(s.id) ?? 0) : 0}
								<tr class="border-b border-hairline/70 last:border-0">
									<td class="px-5 py-1.5">
										<div class="flex text-muted-ink">
											<button class="rounded p-1 hover:bg-accent hover:text-ink disabled:opacity-30" disabled={!board.isAdmin || i === 0} onclick={() => move(i, -1)} aria-label="Move up"><ArrowUp class="size-3.5" /></button>
											<button class="rounded p-1 hover:bg-accent hover:text-ink disabled:opacity-30" disabled={!board.isAdmin || i === rows.length - 1} onclick={() => move(i, 1)} aria-label="Move down"><ArrowDown class="size-3.5" /></button>
										</div>
									</td>
									<td class="px-2 py-1.5">
										<div class="flex items-center gap-2">
											<span class="h-3.5 w-[3px] rounded-full" style:background="var(--cat-{s.category})"></span>
											<input bind:value={s.name} disabled={!board.isAdmin} class="h-8 w-40 rounded-md border border-transparent bg-transparent px-2 hover:border-hairline focus:border-signal focus:outline-none" aria-label="Status name" />
										</div>
									</td>
									<td class="px-2 py-1.5">
										<select bind:value={s.category} disabled={!board.isAdmin} class="h-8 rounded-md border border-hairline bg-surface px-2" aria-label="Category" title={catHelp[s.category]}>
											{#each CATEGORY_ORDER as c (c)}<option value={c}>{c}</option>{/each}
										</select>
									</td>
									<td class="px-2 py-1.5">
										{#if s.category === 'done' || s.category === 'cancelled'}
											<span class="text-muted-ink">Always</span>
										{:else}
											<input type="checkbox" bind:checked={s.satisfies_deps} disabled={!board.isAdmin} class="accent-[var(--signal)]" aria-label="Reaching {s.name} unblocks dependents" />
										{/if}
									</td>
									<td class="tnum px-2 py-1.5 text-right text-muted-ink">{count.toLocaleString()}</td>
									<td class="px-5 py-1.5 text-right">
										<button
											class="rounded p-1 text-muted-ink hover:bg-accent hover:text-destructive disabled:opacity-30 disabled:hover:bg-transparent"
											disabled={!board.isAdmin || count > 0}
											title={count > 0 ? 'Move its tickets elsewhere before deleting' : 'Delete status'}
											onclick={() => (rows = rows.filter((_, j) => j !== i))}
											aria-label="Delete {s.name}"><Trash class="size-3.5" /></button
										>
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
				<footer class="flex items-center gap-2 border-t border-hairline px-5 py-3">
					{#if !board.isAdmin}
						<p class="text-[12.5px] text-muted-ink">Only an admin token can change statuses.</p>
					{:else}
					<Button variant="ghost" size="sm" onclick={() => rows.push({ id: 0, name: 'new_status', category: 'active', position: 0 })}>
						<Plus class="size-4" /> Add status
					</Button>
					{#if dirty}
						<Button variant="ghost" size="sm" class="ml-auto" onclick={() => (rows = clone())}>Discard</Button>
						<Button size="sm" disabled={saving} onclick={save}>Save statuses</Button>
					{/if}
					{/if}
				</footer>
			</section>

			<section id="labels" class="mt-4 scroll-mt-4 rounded-lg border border-hairline bg-surface">
				<header class="border-b border-hairline px-5 py-4">
					<h2 class="text-[15px] font-semibold">Labels</h2>
					<p class="mt-1 max-w-[62ch] text-muted-ink">Created on first use. Use <code>key:value</code> names so agents can filter by key.</p>
					<p class="mt-1 max-w-[62ch] text-muted-ink">
						Pin a label to show it as a one-click filter under the filter bar. Pins are yours, in this browser only.
					</p>
				</header>
				<ul class="grid grid-cols-[repeat(auto-fill,minmax(180px,1fr))] gap-x-6 px-5 py-3">
					{#snippet pin(name: string)}
						{@const pinned = pins.has(name)}
						<button
							type="button"
							class="-my-1 shrink-0 rounded p-1 hover:bg-accent hover:text-ink {pinned ? 'text-ink' : 'text-muted-ink/50'}"
							aria-label="{pinned ? 'Unpin' : 'Pin'} {name}"
							aria-pressed={pinned}
							title={pinned ? 'Unpin: stop showing it as a quick filter' : 'Pin as a quick filter (this browser)'}
							onclick={() => pins.toggle(name)}><Pin class="size-3.5 {pinned ? 'fill-current' : ''}" /></button
						>
					{/snippet}
					{#each board.labels as l (l.id)}
						<li class="flex items-center gap-1 py-1">
							{@render pin(l.name)}
							<span class="min-w-0 flex-1 truncate" title={l.name}>{l.name}</span>
							<span class="tnum text-muted-ink">{(labelCounts.get(l.id) ?? 0).toLocaleString()}</span>
						</li>
					{/each}
					{#each missingPins as name (name)}
						<li class="flex items-center gap-1 py-1">
							{@render pin(name)}
							<span class="min-w-0 flex-1 truncate text-muted-ink" title="{name}: not a label in this workspace">{name}</span>
						</li>
					{/each}
				</ul>
			</section>

			{#if demo}
				<!-- The live demo (T-259) has no server: no tokens, people, sessions, CI, webhooks or audit. -->
			{:else if board.local}
				<!-- A local board (qt ui, T-199) has no sign-in: no tokens, people, sessions, CI or audit. -->
				{#if board.isAdmin}<Hooks />{/if}
			{:else}
				<Tokens rev={authRev} onchange={() => authRev++} />
				{#if board.isAdmin}
					<People onchange={() => authRev++} />
					<Sessions rev={authRev} />
					<CIPolicies onchange={() => authRev++} />
					<Hooks />
					<Audit rev={authRev} />
				{/if}
			{/if}

			<section id="about" class="mt-4 rounded-lg border border-hairline bg-surface">
				<header class="border-b border-hairline px-5 py-4">
					<h2 class="text-[15px] font-semibold">About</h2>
				</header>
				<dl class="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1 px-5 py-3">
					<dt class="text-muted-ink">Server</dt>
					<dd class="font-mono">{board.serverVersion}</dd>
					<dt class="text-muted-ink">Web UI</dt>
					<dd class="font-mono">{board.uiVersion}</dd>
				</dl>
				{#if board.versionMismatch}
					<p class="border-t border-hairline px-5 py-3 text-expiring">
						This page is from a different build than the server. Reload to update it.
					</p>
				{/if}
			</section>
		</div>
	</div>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Delete {board.projectById.get(confirmDelete ?? 0)?.prefix ?? 'project'}?"
	description="It has no tickets, so nothing else changes. This cannot be undone."
	confirmLabel="Delete project"
	onconfirm={() => (confirmDelete === null ? Promise.resolve(true) : board.deleteProject(confirmDelete))}
/>
