<!--
	Settings on a phone (T-166): the index, or one section's screen, keyed by
	the URL hash (/settings#statuses), so Back returns to the index and the
	desktop's #projects and #about links land on the same section.
-->
<script lang="ts">
	import { page } from '$app/state';
	import { board } from '$lib/store.svelte';
	import SettingsIndex from './SettingsIndex.svelte';
	import Screen from './Screen.svelte';
	import Projects from './Projects.svelte';
	import Statuses from './Statuses.svelte';
	import Labels from './Labels.svelte';
	import About from './About.svelte';
	import Tokens from '../../settings/Tokens.svelte';
	import People from '../../settings/People.svelte';
	import Sessions from '../../settings/Sessions.svelte';

	/** authRev: bumped when a revoke or removal can end other tokens and sessions. */
	let { authRev, onchange }: { authRev: number; onchange: () => void } = $props();
	const section = $derived(page.url.hash.slice(1));
	const admin = new Set(['people', 'sessions']);
</script>

{#if admin.has(section) && !board.isAdmin}
	<SettingsIndex />
{:else if section === 'projects'}
	<Projects />
{:else if section === 'statuses'}
	<Statuses />
{:else if section === 'labels'}
	<Labels />
{:else if section === 'about'}
	<About />
{:else if section === 'tokens'}
	<Screen title="Agent tokens">
		<Tokens rev={authRev} {onchange} />
	</Screen>
{:else if section === 'people'}
	<People {onchange} />
{:else if section === 'sessions'}
	<Sessions rev={authRev} />
{:else}
	<SettingsIndex />
{/if}
