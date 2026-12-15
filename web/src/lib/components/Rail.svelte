<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { board } from '$lib/store.svelte';
	import LayoutGrid from '@lucide/svelte/icons/layout-grid';
	import Plus from '@lucide/svelte/icons/plus';
	import Settings from '@lucide/svelte/icons/settings-2';
	import Command from '@lucide/svelte/icons/command';
	import LogOut from '@lucide/svelte/icons/log-out';
	import { signOut } from '$lib/signout.svelte';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import ThemeMenu from './ThemeMenu.svelte';

	// The rail navigates projects; the TopBar switches the view of the one shown.
	const btn = 'flex size-9 shrink-0 items-center justify-center rounded-md text-muted-ink hover:bg-surface hover:text-ink brut:hover:bg-lime brut:hover:text-black';
	// The current place: a surface tile; on the default theme a lime block, as on the docs sidebar.
	const here = '!bg-surface !text-ink brut:!bg-lime brut:!text-black brut:ring-2 brut:ring-ink';
	const onSettings = $derived(page.url.pathname === '/settings');

	/** Show a project (null: all), going back to the views from Settings or a fresh /tickets/AUTH-n. */
	function show(id: number | null) {
		board.showProject(id);
		const p = page.url.pathname;
		if (p === '/settings' || p.startsWith('/tickets/')) goto(board.viewHref(`/${board.lastView}`));
	}
</script>

<nav class="hidden w-14 shrink-0 flex-col items-center gap-1 border-r border-hairline py-3 brut:border-r-[3px] md:flex" aria-label="Projects">
	<a href={board.viewHref(`/${board.lastView}`)} class="mb-3 flex size-9 shrink-0 items-center justify-center rounded-md bg-ink text-[13px] font-bold tracking-tight text-surface" title="cutie">qt</a>
	<div class="flex min-h-0 flex-col items-center gap-1 overflow-y-auto">
		{#if board.projects.length > 1}
			{@const on = board.currentProject === null && !onSettings}
			<button class={[btn, on && here]} onclick={() => show(null)} title="All projects" aria-label="All projects" aria-current={on ? 'true' : undefined}>
				<LayoutGrid class="size-[18px]" />
			</button>
		{/if}
		{#each board.projects as p (p.id)}
			{@const on = (board.currentProject === p.id || board.projects.length === 1) && !onSettings}
			<button
				class={[btn, 'px-0.5 font-mono text-[10.5px] font-semibold tracking-tight', on && here]}
				onclick={() => show(board.projects.length === 1 ? null : p.id)}
				title="{p.prefix} · {p.name}"
				aria-label="{p.name} ({p.prefix})"
				aria-current={on ? 'true' : undefined}
			>
				<span class="truncate">{p.prefix.slice(0, 4)}</span>
			</button>
		{/each}
		{#if board.isAdmin}
			<a href="/settings#projects" class={btn} title="Create project" aria-label="Create project"><Plus class="size-[18px]" /></a>
		{/if}
	</div>
	<a
		href="/settings"
		class={[btn, 'mt-2', onSettings && here]}
		title="Settings"
		aria-label="Settings"
		aria-current={onSettings ? 'page' : undefined}
	>
		<Settings class="size-[18px]" />
	</a>
	<div class="mt-auto flex flex-col items-center gap-1">
		<button class={btn} onclick={() => (board.palette = true)} title="Command palette (⌘K)" aria-label="Command palette">
			<Command class="size-[18px]" />
		</button>
		<ThemeMenu class={btn} />
		{#if !board.mock && !board.local}
			<button class={btn} onclick={() => signOut.start()} title="Sign out" aria-label="Sign out">
				<LogOut class="size-[18px]" />
			</button>
		{/if}
		<span
			class="mt-2 flex size-8 items-center justify-center rounded-full bg-muted text-[12px] font-semibold"
			title="{board.local ? 'Acting as' : 'Signed in as'} {board.me} ({board.scope} access)"
		>
			{board.me.charAt(0).toUpperCase()}
		</span>
		<a
			href="/settings#about"
			class="mt-1 max-w-12 truncate font-mono text-[10px] text-muted-ink hover:text-ink"
			class:!text-expiring={board.versionMismatch}
			title={board.versionMismatch
				? `UI build ${board.uiVersion} ≠ server ${board.serverVersion}: reload to update`
				: `cutie ${board.serverVersion}`}
		>
			{board.serverVersion}
		</a>
	</div>
</nav>
<ConfirmDialog
	bind:open={() => signOut.unsaved.length > 0, (o) => !o && (signOut.unsaved = [])}
	title="Sign out and discard unsaved drafts?"
	description="{signOut.unsaved.join(', ')} {signOut.unsaved.length === 1 ? 'has' : 'have'} unsaved changes. Signing out discards them, here and in this browser's storage."
	confirmLabel="Discard and sign out"
	onconfirm={async () => {
		await signOut.discardAndSignOut();
		return true;
	}}
/>
