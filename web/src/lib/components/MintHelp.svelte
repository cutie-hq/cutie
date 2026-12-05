<script lang="ts">
	import Copy from '@lucide/svelte/icons/copy';
	import { authMethods } from '$lib/backend/http';

	/*
	 * What to do when this sign-in can't create credentials (me.can_mint is
	 * false, T-169): the server command that makes a token, filled in for this
	 * workspace and principal; an SSO sign-in when the server has one; and the
	 * opt-in flag. Used by Settings → Agent tokens and the approve page.
	 */

	let {
		workspace,
		principal,
		approve = false
	}: {
		workspace: string;
		principal: string;
		/** The approve page: approving needs SSO or the flag; the command is the way around it. */
		approve?: boolean;
	} = $props();

	let sso = $state(false);
	let copied = $state(false);

	$effect(() => {
		authMethods()
			.then((m) => (sso = !!m.oidc))
			.catch(() => (sso = false));
	});

	const command = $derived(`qt admin token add ${workspace} ${principal} --scope write`);
	const ssoHref = $derived(
		'/v1/auth/oidc/login?next=' + encodeURIComponent(typeof location === 'undefined' ? '/' : location.pathname + location.search)
	);

	async function copy() {
		try {
			await navigator.clipboard.writeText(command);
			copied = true;
		} catch {
			// clipboard refused: the command is selectable
		}
	}
</script>

{#snippet cmd()}
	<div class="mt-1.5 flex items-center gap-2">
		<!-- One nowrap span per word: lines break only at spaces, never after a flag's hyphens. -->
		<code class="min-w-0 flex-1 break-words rounded-md border border-hairline bg-surface px-2 py-1 font-mono text-[12.5px]"
			>{#each command.split(' ') as word, i (i)}{#if i}{' '}{/if}<span class="whitespace-nowrap">{word}</span>{/each}</code
		>
		<button
			class="shrink-0 rounded p-1 text-muted-ink hover:bg-accent hover:text-ink"
			aria-label="Copy the command"
			title={copied ? 'Copied' : 'Copy'}
			onclick={copy}><Copy class="size-3.5" /></button
		>
	</div>
{/snippet}

{#snippet flag()}
	start the server with <code class="font-mono text-[12.5px]">--insecure-token-minting</code>
	(<code class="font-mono text-[12.5px]">CUTIE_INSECURE_TOKEN_MINTING=1</code>), which lets tokens create tokens
{/snippet}

<div class="text-[13px]" role="note">
	{#if approve}
		<p>
			<strong>To approve this</strong>, {#if sso}<a class="underline" href={ssoHref}>sign in with SSO</a> or {/if}{@render flag()}.
		</p>
		<p class="mt-2">Or skip approval: create a token on the server and paste it into the client.</p>
		{@render cmd()}
	{:else}
		<p><strong>To create a token</strong>, run this on the server:</p>
		{@render cmd()}
		<p class="mt-2">
			To create and rotate tokens here instead, {#if sso}<a class="underline" href={ssoHref}>sign in with SSO</a> or {/if}{@render flag()}.
		</p>
	{/if}
</div>
