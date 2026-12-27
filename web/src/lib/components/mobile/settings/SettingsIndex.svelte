<!--
	The phone Settings index (T-166): one list of sections, each its own
	screen (/settings#<section>). Admin-only sections show for admins, as the
	API allows. Account holds what the desktop Rail does: theme, mode and sign-out.
-->
<script lang="ts">
	import { setMode, userPrefersMode } from 'mode-watcher';
	import { currentTheme, modes, themes, toggleTheme } from '$lib/theme';
	import { board } from '$lib/store.svelte';
	import { signOut } from '$lib/signout.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import * as kit from '../kit';
	import { demo } from '$lib/demo';

	// Each tap moves Mode on to the next of light, dark and system.
	const modeAt = $derived(Math.max(0, modes.findIndex((m) => m.value === userPrefersMode.current)));
	const nextMode = () => setMode(modes[(modeAt + 1) % modes.length].value);

	type Row = { href: string; name: string; sum?: string };
	const groups = $derived.by(() => {
		const out: { name: string; rows: Row[] }[] = [
			{
				name: 'Workspace',
				rows: [
					{ href: '#projects', name: 'Projects', sum: board.projects.map((p) => p.prefix).join(', ') },
					{ href: '#statuses', name: 'Statuses', sum: `${board.statuses.length} in board order` },
					{ href: '#labels', name: 'Labels', sum: String(board.labels.length) },
					{ href: '#about', name: 'About', sum: board.serverVersion }
				]
			},
			{
				name: 'Access',
				rows: [
					...(board.isAdmin ? [{ href: '#people', name: 'People', sum: `${board.members.length} members` }] : []),
					{ href: '#tokens', name: 'Agent tokens' },
					...(board.isAdmin
						? [
								{ href: '#ci', name: 'CI jobs' },
								{ href: '#sessions', name: 'Sessions' },
								{ href: '#audit', name: 'Audit log' }
							]
						: [])
				]
			}
		];
		// A local board (qt ui) has no sign-in: no tokens, people, sessions, CI or audit (T-199).
		// The live demo (T-259) has no server: no access sections and no webhooks.
		if (board.local || demo) out.splice(1, 1);
		if (board.isAdmin && !demo) out.push({ name: 'Integrations', rows: [{ href: '#hooks', name: 'Webhooks' }] });
		return out;
	});
</script>

<div class="h-full overflow-y-auto overscroll-contain pb-8">
	<div class="flex h-[52px] items-center px-4">
		<span class="text-[20px] font-bold tracking-[-0.01em]">{board.workspace}</span>
	</div>
	<h1 class="px-4 pt-2 text-[28px] leading-[1.1] font-bold tracking-[-0.02em]">Settings</h1>
	{#each groups as g (g.name)}
		<h2 class="mx-4 mt-5 mb-2 text-[14px] font-semibold text-muted-ink">{g.name}</h2>
		<nav class="mx-4 {kit.rows}" aria-label={g.name}>
			{#each g.rows as r (r.href)}
				<a href={r.href} class={kit.row}>
					<span class="flex-1 font-medium">{r.name}</span>
					{#if r.sum}<span class="max-w-[45%] truncate text-[14px] text-muted-ink">{r.sum}</span>{/if}
					<ChevronRight class="size-4 shrink-0 text-muted-ink" />
				</a>
			{/each}
		</nav>
	{/each}

	<h2 class="mx-4 mt-5 mb-2 text-[14px] font-semibold text-muted-ink">Account</h2>
	<div class="mx-4 {kit.rows}">
		<button class={kit.row} onclick={toggleTheme}>
			<span class="flex-1 font-medium">Theme</span>
			<span class="text-[14px] text-muted-ink">{themes.find((t) => t.value === currentTheme())?.label}</span>
		</button>
		<button class={kit.row} onclick={nextMode}>
			<span class="flex-1 font-medium">Mode</span>
			<span class="text-[14px] text-muted-ink">{modes[modeAt].label}</span>
		</button>
		{#if !board.mock && !board.local}
			<button class="{kit.row} text-destructive" onclick={() => signOut.start()}>
				<span class="flex-1 font-medium">Sign out</span>
			</button>
		{/if}
	</div>
	<p class="mx-4 mt-4 text-[14px] text-muted-ink">
		{board.local ? 'Acting as' : 'Signed in as'} {board.me}, {board.scope} access.{#if !board.isAdmin}{' '}Only an admin can change workspace settings.{/if}
	</p>
</div>
