<!--
	The live demo's banner (T-259): on every view of the demo build only, in
	the page flow above the app, never over it. Its height is --demo-top on
	:root, which the app shells and the fixed ticket surfaces (TicketPanel, the
	phone's TicketPage) start below; outside the demo the variable is unset (0).
	✕ hides it for this browser session only.
-->
<script lang="ts">
	import { onMount } from 'svelte';
	import X from '@lucide/svelte/icons/x';
	import { bannerDismissed, dismissBanner } from '$lib/demo-config';

	const QUICKSTART = 'https://cutie.sh/docs/quickstart/';
	const store = () => (typeof sessionStorage === 'undefined' ? null : sessionStorage);

	let hidden = $state(bannerDismissed(store()));
	let height = $state(0);

	$effect(() => {
		document.documentElement.style.setProperty('--demo-top', `${hidden ? 0 : height}px`);
	});
	onMount(() => () => document.documentElement.style.removeProperty('--demo-top'));

	function dismiss() {
		dismissBanner(store());
		hidden = true;
	}
</script>

{#if !hidden}
	<div
		bind:offsetHeight={height}
		role="note"
		aria-label="Demo"
		class="flex items-start gap-2 border-b border-hairline bg-lime px-3 py-1.5 text-[13px] leading-snug text-black brut:border-b-[3px] brut:border-ink md:items-center md:px-4"
	>
		<p class="min-w-0 flex-1">
			<span class="font-semibold">Demo:</span>
			<span class="max-md:hidden">
				this board runs entirely in your browser with simulated agents. Changes stay on your computer and are lost when you reload. Not
				for real projects.
			</span>
			<span class="md:hidden">in your browser with simulated agents. Changes are lost on reload. Not for real projects.</span>
			<a href={QUICKSTART} class="font-semibold whitespace-nowrap underline underline-offset-2">Install cutie →</a>
		</p>
		<button
			class="-my-1 -mr-1 flex size-7 shrink-0 items-center justify-center rounded hover:bg-black/10"
			onclick={dismiss}
			title="Hide for this session"
			aria-label="Hide the demo banner for this session"><X class="size-4" /></button
		>
	</div>
{/if}
