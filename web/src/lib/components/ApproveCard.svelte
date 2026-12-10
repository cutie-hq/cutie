<script lang="ts">
	import type { Snippet } from 'svelte';
	import { Button } from '$lib/components/ui/button';
	import MintHelp from '$lib/components/MintHelp.svelte';
	import type { Me } from '$lib/api/types';
	import type { Scope } from '$lib/types';

	/*
	 * The approve page shared by a CLI sign-in (/device) and an MCP client's
	 * authorization (/oauth/authorize): a signed-in person checks a request
	 * is theirs, picks the access (at most their own scope) and approves or
	 * denies it. The page loads `me` and the request; this draws the card.
	 * Approving makes a credential, which takes an SSO sign-in unless the
	 * server allows tokens to mint (me.can_mint, T-169); denying never does.
	 */

	const ORDER: Scope[] = ['read', 'write', 'admin'];

	let {
		title,
		me,
		error = '',
		busy = false,
		done = null,
		scope = $bindable(),
		entry,
		request,
		onapprove,
		ondeny
	}: {
		title: string;
		/** Who is signed in; null while loading. */
		me: Me | null;
		error?: string;
		busy?: boolean;
		/** After deciding: what happened. */
		done?: { title: string; text: string } | null;
		scope: Scope;
		/** Shown instead of a request (e.g. a code to type, or the way back to an app after an error). */
		entry?: Snippet;
		/** The loaded request's details; it renders the Access row it is given (a <dt>/<dd> pair). */
		request?: Snippet<[Snippet]>;
		onapprove: () => void;
		ondeny: () => void;
	} = $props();

	const allowed = $derived(me ? ORDER.slice(0, ORDER.indexOf(me.scope) + 1) : []);
</script>

{#snippet access()}
	<dt class="text-muted-ink">Access</dt>
	<dd>
		{#if allowed.length > 1}
			<select bind:value={scope} class="h-7 rounded-md border border-hairline bg-surface px-1.5" aria-label="Access">
				{#each allowed as s (s)}<option value={s}>{s}</option>{/each}
			</select>
		{:else}
			{scope}
		{/if}
	</dd>
{/snippet}

<div class="flex min-h-dvh items-center justify-center px-4 max-md:items-stretch max-md:px-0">
	<div class="w-full max-w-[420px] rounded-xl border-(length:--edge) border-hairline bg-surface shadow-lift p-6 max-md:flex max-md:max-w-none max-md:flex-col max-md:rounded-none max-md:border-0 max-md:shadow-none max-md:px-6 max-md:pt-[18dvh] max-md:pb-[max(28px,env(safe-area-inset-bottom))]">
		<div class="flex items-center gap-3 max-md:flex-col max-md:items-start max-md:gap-5">
			<span class="flex size-9 items-center justify-center rounded-md bg-ink text-[13px] font-bold tracking-tight text-surface max-md:size-12 max-md:rounded-xl max-md:text-[18px]">qt</span>
			<h1 class="text-[17px] font-semibold max-md:text-[30px] max-md:leading-tight max-md:font-bold max-md:tracking-[-0.02em]">{title}</h1>
		</div>

		{#if error}
			<p class="mt-4 text-[13px] text-destructive" role="alert">{error}</p>
		{/if}

		{#if !me}
			{#if !error}<p class="mt-4 text-[13px] text-muted-ink">Loading...</p>{/if}
		{:else if done}
			<h2 class="mt-5 text-[15px] font-semibold">{done.title}</h2>
			<p class="mt-1.5 text-[13px] text-muted-ink">{done.text}</p>
		{:else if entry}
			{@render entry()}
		{:else if request}
			{@render request(access)}
			{#if !me.can_mint}
				<div class="mt-4">
					<MintHelp workspace={me.workspace} principal={me.principal} approve />
				</div>
			{/if}
			<div class="mt-5 flex gap-2 max-md:mt-auto max-md:flex-col max-md:gap-2.5 max-md:pt-6">
				{#if me.can_mint}
					<Button class="flex-1 max-md:h-[52px] max-md:flex-none max-md:text-[16px]" disabled={busy} onclick={onapprove}>Approve</Button>
				{/if}
				<Button variant="outline" class="flex-1 max-md:h-[52px] max-md:flex-none max-md:text-[16px] max-md:font-semibold max-md:text-destructive" disabled={busy} onclick={ondeny}>Deny</Button>
			</div>
		{:else if !error}
			<p class="mt-4 text-[13px] text-muted-ink">Loading...</p>
		{/if}
	</div>
</div>
