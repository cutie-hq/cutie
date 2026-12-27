<!--
	Settings on a phone (T-166): the index, or one section's screen, keyed by
	the URL hash (/settings#statuses), so Back returns to the index and the
	desktop's #projects and #about links land on the same section.
-->
<script lang="ts">
	import { page } from '$app/state';
	import { board } from '$lib/store.svelte';
	import SettingsIndex from './SettingsIndex.svelte';
	import Projects from './Projects.svelte';
	import Statuses from './Statuses.svelte';
	import Labels from './Labels.svelte';
	import About from './About.svelte';
	import Tokens from '../../settings/Tokens.svelte';
	import People from '../../settings/People.svelte';
	import Sessions from '../../settings/Sessions.svelte';
	import CIPolicies from '../../settings/CIPolicies.svelte';
	import Hooks from '../../settings/Hooks.svelte';
	import Audit from '../../settings/Audit.svelte';
	import { demo } from '$lib/demo';

	/** authRev: bumped when a revoke or removal can end other tokens and sessions. */
	let { authRev, onchange }: { authRev: number; onchange: () => void } = $props();
	const section = $derived(page.url.hash.slice(1));
	const admin = new Set(['people', 'sessions', 'ci', 'hooks', 'audit']);
	/** Sections a local board (qt ui, T-199) doesn't have: they need sign-in. */
	const hosted = new Set(['tokens', 'people', 'sessions', 'ci', 'audit']);
	/** The live demo (T-259) has no server: none of those, and no webhooks. */
	const server = new Set([...hosted, 'hooks']);
</script>

{#if (admin.has(section) && !board.isAdmin) || (hosted.has(section) && board.local) || (server.has(section) && demo)}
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
	<Tokens rev={authRev} {onchange} />
{:else if section === 'people'}
	<People {onchange} />
{:else if section === 'sessions'}
	<Sessions rev={authRev} />
{:else if section === 'ci'}
	<CIPolicies {onchange} />
{:else if section === 'hooks'}
	<Hooks />
{:else if section === 'audit'}
	<Audit rev={authRev} />
{:else}
	<SettingsIndex />
{/if}
