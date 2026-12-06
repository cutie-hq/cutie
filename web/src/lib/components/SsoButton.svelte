<script lang="ts">
	import KeyRound from '@lucide/svelte/icons/key-round';
	import { Button } from '$lib/components/ui/button';
	import { provider } from '$lib/auth/providers';

	/**
	 * The identity-provider sign-in button: the provider's branded button
	 * when `name` is one we recognise, else a generic one. Its accessible
	 * name is always "Sign in with …". `href` is a server route, so this is
	 * a full navigation.
	 */
	let { name, href }: { name: string; href: string } = $props();

	const p = $derived(provider(name));
</script>

{#snippet themed(light: string, dark: string | undefined, alt: string, cls: string)}
	<img src={light} {alt} class="{cls} {dark ? 'dark:hidden' : ''}" />
	{#if dark}<img src={dark} {alt} class="{cls} hidden dark:block" />{/if}
{/snippet}

{#if p?.kind === 'button'}
	<!-- The brand's own pre-made button, shown as is, at its own size. -->
	<a
		{href}
		data-sveltekit-reload
		class="mx-auto mt-5 flex w-fit rounded-[4px] outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
	>
		{@render themed(p.light, p.dark, p.alt, 'h-10 w-auto')}
	</a>
{:else}
	<!-- T-147: a long provider name wraps inside the button instead of running off it. -->
	<Button {href} data-sveltekit-reload variant={p ? 'outline' : 'default'} class="mt-5 flex h-auto min-h-8 w-full py-1 text-center whitespace-normal max-md:min-h-12 max-md:text-[16px]">
		{#if p?.kind === 'lockup'}
			Sign in with {@render themed(p.light, p.dark, name, p.size ?? 'h-4 w-auto')}
		{:else if p}
			{@render themed(p.light, p.dark, '', p.size ?? 'size-4')}
			Sign in with {name}
		{:else}
			<KeyRound aria-hidden="true" />
			Sign in with {name}
		{/if}
	</Button>
{/if}
