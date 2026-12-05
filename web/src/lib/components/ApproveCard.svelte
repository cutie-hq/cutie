<script lang="ts">
	import type { Snippet } from 'svelte';
	import { Button } from '$lib/components/ui/button';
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

<div class="flex min-h-dvh items-center justify-center px-4">
	<div class="w-full max-w-[420px] rounded-xl border border-hairline bg-surface p-6">
		<div class="flex items-center gap-3">
			<span class="flex size-9 items-center justify-center rounded-md bg-ink text-[13px] font-bold tracking-tight text-surface">qt</span>
			<h1 class="text-[17px] font-semibold">{title}</h1>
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
				<p class="mt-4 text-[13px] text-muted-ink" role="note">
					Sign-ins are approved from an SSO sign-in. You signed in with a token, so you can't approve this here. An admin can
					run <code class="font-mono text-[12.5px]">qt admin token add</code> on the server instead.
				</p>
			{/if}
			<div class="mt-5 flex gap-2">
				{#if me.can_mint}
					<Button class="flex-1" disabled={busy} onclick={onapprove}>Approve</Button>
				{/if}
				<Button variant="outline" class="flex-1" disabled={busy} onclick={ondeny}>Deny</Button>
			</div>
		{:else if !error}
			<p class="mt-4 text-[13px] text-muted-ink">Loading...</p>
		{/if}
	</div>
</div>
