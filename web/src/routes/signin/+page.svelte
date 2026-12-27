<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import SsoButton from '$lib/components/SsoButton.svelte';
	import { authMethods, signIn } from '$lib/backend/http';
	import { ApiError } from '$lib/types';
	import type { AuthMethods } from '$lib/api/types';
	import { goto } from '$app/navigation';
	import { demo } from '$lib/demo';

	let token = $state('');
	let busy = $state(false);
	/** What the server offers besides a token; null until it answers. */
	let methods = $state<AuthMethods | null>(null);
	let showToken = $state(false);

	/** Where an identity-provider sign-in came back with no session. */
	const returned: Record<string, string> = {
		not_invited: 'You’re not invited to this cutie server. Ask an admin to invite the email your identity provider uses.',
		denied: 'Sign-in was cancelled.',
		failed: 'Sign-in failed. Try again, or use an API token.'
	};
	const reason = new URLSearchParams(location.search).get('error') ?? '';
	let error = $state(returned[reason] ?? '');

	$effect(() => {
		// The live demo (T-259) has no server to sign in to or approve on.
		if (demo) return void goto('/board', { replaceState: true });
		authMethods()
			.then((m) => (methods = m))
			.catch(() => (methods = {}));
	});
	const sso = $derived(!!methods?.oidc);

	/**
	 * Where to go after signing in: `?next=` when it is a path on this
	 * origin, else the board. Parsing as a URL also catches `/\host` and
	 * other forms that browsers read as protocol-relative. Return the
	 * absolute href: the parsed pathname can itself start with `//`
	 * (`/.//evil.com`), which would be protocol-relative again.
	 */
	function returnTo(): string {
		const next = new URLSearchParams(location.search).get('next');
		if (!next?.startsWith('/')) return '/board';
		try {
			const u = new URL(next, location.origin);
			if (u.origin !== location.origin || u.pathname === '/signin') return '/board';
			return u.href;
		} catch {
			return '/board';
		}
	}

	/**
	 * The browser refuses this site's cookies. Chrome keeps
	 * `navigator.cookieEnabled` true even then, so also try setting one.
	 */
	function cookiesBlocked(): boolean {
		if (!navigator.cookieEnabled) return true;
		document.cookie = 'cutie_cookie_probe=1; path=/; SameSite=Strict';
		const kept = document.cookie.includes('cutie_cookie_probe=1');
		document.cookie = 'cutie_cookie_probe=; path=/; max-age=0; SameSite=Strict';
		return !kept;
	}

	/** The provider's round trip: the server's login route, carrying where to go after. */
	function ssoHref(): string {
		const u = new URL(returnTo(), location.origin);
		return '/v1/auth/oidc/login?next=' + encodeURIComponent(u.pathname + u.search);
	}

	async function submit(e: Event) {
		e.preventDefault();
		if (!token.trim() || busy) return;
		if (cookiesBlocked()) {
			// The session is a cookie; without it the board bounces back here.
			error = 'This browser blocks cookies for this site, and signing in needs one. Allow cookies here, then try again.';
			return;
		}
		busy = true;
		error = '';
		try {
			await signIn(token.trim());
			// A full load, so the board boots with the new session.
			location.assign(returnTo());
		} catch (err) {
			error = !(err instanceof ApiError)
				? 'Could not reach the server. Check that qt serve is running.'
				: err.code === 'unauthorized'
					? 'That token is not valid, or it has been revoked.'
					: err.message;
			busy = false;
		}
	}
</script>

<svelte:head><title>Sign in · cutie</title></svelte:head>

<div class="flex min-h-dvh items-center justify-center px-4 max-md:items-stretch max-md:px-0">
	<form onsubmit={submit} class="w-full max-w-[400px] rounded-xl border-(length:--edge) border-hairline bg-surface shadow-lift p-6 max-md:flex max-md:max-w-none max-md:flex-col max-md:rounded-none max-md:border-0 max-md:shadow-none max-md:px-6 max-md:pt-[18dvh] max-md:pb-[max(28px,env(safe-area-inset-bottom))]">
		<div class="flex items-center gap-3 max-md:flex-col max-md:items-start max-md:gap-5">
			<span class="flex size-9 items-center justify-center rounded-md bg-ink text-[13px] font-bold tracking-tight text-surface max-md:size-12 max-md:rounded-xl max-md:text-[18px]">qt</span>
			<h1 class="text-[17px] font-semibold max-md:text-[30px] max-md:leading-tight max-md:font-bold max-md:tracking-[-0.02em]">Sign in to cutie</h1>
		</div>
		{#if reason === 'not_invited'}
			<h2 class="mt-5 text-[15px] font-semibold">Not invited</h2>
		{/if}
		{#if error}
			<p class="mt-3 text-[13px] {reason === 'not_invited' ? '' : 'text-destructive'}" role="alert">{error}</p>
		{/if}
		{#if sso}
			<SsoButton name={methods?.oidc_name ?? ''} href={ssoHref()} />
			{#if !showToken}
				<button type="button" class="mt-3 w-full text-center text-[12.5px] text-muted-ink hover:text-ink" onclick={() => (showToken = true)}>
					Use an API token instead
				</button>
			{/if}
		{/if}
		{#if methods && (!sso || showToken)}
			<label for="token" class="mt-5 block text-[13px] font-medium max-md:text-[15px]">API token</label>
			<input
				id="token"
				type="password"
				autocomplete="current-password"
				bind:value={token}
				placeholder="cutie_..."
				class="mt-1.5 h-9 w-full rounded-md border border-hairline bg-transparent px-3 text-[13.5px] focus:border-signal focus:outline-none max-md:h-12 max-md:text-[16px]"
			/>
			<p class="mt-2 text-[12.5px] text-muted-ink max-md:text-[14px]">
				Ask an admin for one, or mint one on the server with <code class="max-md:break-words"
					>{#each 'qt admin token add <workspace> <you> --scope admin'.split(' ') as w, i (i)}{#if i}{' '}{/if}<span class="max-md:whitespace-nowrap">{w}</span>{/each}</code
				>.
				A read token gives a view-only board.
			</p>
			<span class="hidden max-md:block max-md:min-h-6 max-md:flex-1" aria-hidden="true"></span>
			<Button type="submit" variant={sso ? 'outline' : 'default'} class="mt-5 w-full max-md:mt-auto max-md:h-[52px] max-md:text-[16px]" disabled={!token.trim() || busy}
				>{busy ? 'Signing in...' : 'Sign in'}</Button
			>
		{/if}
	</form>
</div>
