<script lang="ts">
	import { page } from '$app/state';
	import { toggleMode, mode } from 'mode-watcher';
	import { board } from '$lib/store.svelte';
	import Kanban from '@lucide/svelte/icons/square-kanban';
	import Rows from '@lucide/svelte/icons/rows-3';
	import Workflow from '@lucide/svelte/icons/workflow';
	import Settings from '@lucide/svelte/icons/settings-2';
	import Moon from '@lucide/svelte/icons/moon';
	import Sun from '@lucide/svelte/icons/sun';
	import Command from '@lucide/svelte/icons/command';
	import LogOut from '@lucide/svelte/icons/log-out';

	const items = [
		{ href: '/board', label: 'Board', icon: Kanban },
		{ href: '/list', label: 'List', icon: Rows },
		{ href: '/graph', label: 'Graph', icon: Workflow },
		{ href: '/settings', label: 'Settings', icon: Settings }
	];
	// A fresh /tickets/T-n draws the last view behind the full view.
	const current = $derived(page.url.pathname.startsWith('/tickets/') ? `/${board.lastView}` : page.url.pathname);
	const btn = 'flex size-9 items-center justify-center rounded-md text-muted-ink hover:bg-surface hover:text-ink';
</script>

<nav class="hidden w-14 shrink-0 flex-col items-center gap-1 border-r border-hairline py-3 md:flex" aria-label="Main">
	<a href="/board" class="mb-3 flex size-9 items-center justify-center rounded-md bg-ink text-[13px] font-bold tracking-tight text-surface" title="quick-ticket">qt</a>
	{#each items as it (it.href)}
		<a
			href={it.href}
			class={btn}
			class:!bg-surface={current === it.href}
			class:!text-ink={current === it.href}
			title={it.label}
			aria-label={it.label}
		>
			<it.icon class="size-[18px]" />
		</a>
	{/each}
	<div class="mt-auto flex flex-col items-center gap-1">
		<button class={btn} onclick={() => (board.palette = true)} title="Command palette (⌘K)" aria-label="Command palette">
			<Command class="size-[18px]" />
		</button>
		<button class={btn} onclick={toggleMode} title="Toggle theme" aria-label="Toggle theme">
			{#if mode.current === 'dark'}<Sun class="size-[18px]" />{:else}<Moon class="size-[18px]" />{/if}
		</button>
		{#if !board.mock}
			<button class={btn} onclick={() => board.signOut()} title="Sign out" aria-label="Sign out">
				<LogOut class="size-[18px]" />
			</button>
		{/if}
		<span
			class="mt-2 flex size-8 items-center justify-center rounded-full bg-muted text-[12px] font-semibold"
			title="Signed in as {board.me} ({board.scope} access)"
		>
			{board.me.charAt(0).toUpperCase()}
		</span>
		<a
			href="/settings#about"
			class="mt-1 max-w-12 truncate font-mono text-[10px] text-muted-ink hover:text-ink"
			class:!text-expiring={board.versionMismatch}
			title={board.versionMismatch
				? `UI build ${board.uiVersion} ≠ server ${board.serverVersion}: reload to update`
				: `quick-ticket ${board.serverVersion}`}
		>
			{board.serverVersion}
		</a>
	</div>
</nav>
