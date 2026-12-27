<script lang="ts">
	import type { Snippet } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { Button } from '$lib/components/ui/button';
	import ApproveCard from '$lib/components/ApproveCard.svelte';
	import { decideOAuth, oauthRequest, whoAmI } from '$lib/backend/http';
	import { ApiError, type Scope } from '$lib/types';
	import type { Me, OAuthRequest } from '$lib/api/types';
	import { demo } from '$lib/demo';

	/*
	 * The MCP OAuth authorization endpoint (T-117): an app that connects by
	 * URL (a claude.ai connector) sends the person here. Signed in (signed
	 * out, this goes through sign-in and back with the request), they check
	 * who is asking and where the access goes, and approve: through the
	 * identity provider, or with a token where the server allows tokens to
	 * mint (me.can_mint, T-169). The browser then returns to the app with a
	 * code it trades for a token that acts as them.
	 */

	let me = $state<Me | null>(null);
	let req = $state<OAuthRequest | null>(null);
	let error = $state('');
	let scope = $state<Scope>('write');
	let busy = $state(false);
	let done = $state<{ title: string; text: string } | null>(null);
	/** Where to tell the app its request failed: offered, never followed by itself. */
	let back = $state('');

	/** The authorization request, exactly as the app sent it: the server checks it again on approval. */
	const query = $derived(page.url.search.replace(/^\?/, ''));

	function fail(err: unknown) {
		if (err instanceof ApiError && err.code === 'unauthorized') {
			goto('/signin?next=' + encodeURIComponent(location.pathname + location.search));
			return;
		}
		// A request the app should hear about carries the way back to it.
		// Anyone can register a redirect URI, so following it unasked would
		// make this page an open redirect (RFC 9700 §4.11.2): offer it.
		const to = err instanceof ApiError ? err.extra?.redirect : undefined;
		if (typeof to === 'string') back = to;
		error = !(err instanceof ApiError) ? 'Could not reach the server.' : err.hint ? `${err.message}. ${err.hint}.` : err.message;
	}

	$effect(() => {
		// The live demo (T-259) has no server to sign in to or approve on.
		if (demo) return void goto('/board', { replaceState: true });
		whoAmI()
			.then((m) => (me = m))
			.catch(fail);
	});

	$effect(() => {
		const q = query;
		if (!me) return;
		oauthRequest(q)
			.then((r) => {
				req = r;
				scope = r.access;
			})
			.catch(fail);
	});

	async function decide(approve: boolean) {
		if (!req || busy) return;
		busy = true;
		try {
			const { redirect } = await decideOAuth(query, approve, scope);
			done = approve
				? { title: `${req.client} connected`, text: `Returning you to ${req.client}. Revoke it any time in Settings → Agent tokens.` }
				: { title: 'Access denied', text: `Nothing was connected. Returning you to ${req.client}.` };
			location.assign(redirect);
		} catch (err) {
			fail(err);
			busy = false;
		}
	}
</script>

<svelte:head><title>Connect an app · cutie</title></svelte:head>

{#snippet details(access: Snippet)}
	{#if req && me}
		<p class="mt-5 text-[13.5px]">
			<b>{req.client}</b> wants to use cutie as you ({me.principal}).
		</p>
		<div class="mt-4 rounded-lg border border-hairline px-4 py-3 text-center">
			<div class="text-[12.5px] text-muted-ink">Approving sends access to</div>
			<div class="mt-1 font-mono text-[18px] font-semibold break-all" aria-label="Destination">{req.redirect_host}</div>
			{#if req.local}
				<div class="mt-1 text-[12.5px] text-muted-ink">a program on this computer</div>
			{/if}
		</div>
		<dl class="mt-4 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13px]">
			{@render access()}
		</dl>
		<p class="mt-3 text-[12.5px] text-muted-ink">
			Approve only if you just chose to connect {req.client} to cutie{req.local ? ' and started it yourself' : ''}. The app
			names itself; the destination above is where the access really goes.
		</p>
	{/if}
{/snippet}

{#snippet returnToApp()}
	<p class="mt-3 text-[12.5px] text-muted-ink">Nothing was connected. The app can be told so at:</p>
	<Button href={back} variant="outline" class="mt-3 w-full font-mono break-all">Return to {new URL(back).host}</Button>
{/snippet}

<ApproveCard
	title="Connect an app"
	{me}
	{error}
	{busy}
	{done}
	bind:scope
	entry={back ? returnToApp : undefined}
	request={req ? details : undefined}
	onapprove={() => decide(true)}
	ondeny={() => decide(false)}
/>
