<!-- The phone's view switcher (T-166): Board, List, Graph and Settings. -->
<script lang="ts">
	import { page } from '$app/state';
	import { board } from '$lib/store.svelte';
	import Kanban from '@lucide/svelte/icons/square-kanban';
	import List from '@lucide/svelte/icons/list';
	import Network from '@lucide/svelte/icons/network';
	import Settings from '@lucide/svelte/icons/settings-2';

	const tabs = [
		{ href: '/board', label: 'Board', icon: Kanban },
		{ href: '/list', label: 'List', icon: List },
		{ href: '/graph', label: 'Graph', icon: Network },
		{ href: '/settings', label: 'Settings', icon: Settings }
	];
	// A /tickets/AUTH-n page belongs to the view it was opened from.
	const current = $derived(page.url.pathname.startsWith('/tickets/') ? `/${board.lastView}` : page.url.pathname);
</script>

<nav
	aria-label="Views"
	class="grid shrink-0 grid-cols-4 border-t border-hairline bg-surface pb-[env(safe-area-inset-bottom)]"
>
	{#each tabs as t (t.href)}
		{@const on = current === t.href}
		<a
			href={t.href}
			aria-current={on ? 'page' : undefined}
			class="flex h-[58px] flex-col items-center justify-center gap-0.5 text-[12.5px] {on ? 'font-semibold text-ink' : 'font-medium text-muted-ink'}"
		>
			<t.icon class="size-[22px]" strokeWidth={on ? 2.2 : 1.9} />
			{t.label}
		</a>
	{/each}
</nav>
