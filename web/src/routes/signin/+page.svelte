<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { signIn } from '$lib/backend/http';
	import { ApiError } from '$lib/types';

	let token = $state('');
	let error = $state('');
	let busy = $state(false);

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
		document.cookie = 'qt_cookie_probe=1; path=/; SameSite=Strict';
		const kept = document.cookie.includes('qt_cookie_probe=1');
		document.cookie = 'qt_cookie_probe=; path=/; max-age=0; SameSite=Strict';
		return !kept;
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

<svelte:head><title>Sign in · quick-ticket</title></svelte:head>

<div class="flex min-h-dvh items-center justify-center px-4">
	<form onsubmit={submit} class="w-full max-w-[400px] rounded-xl border border-hairline bg-surface p-6">
		<div class="flex items-center gap-3">
			<span class="flex size-9 items-center justify-center rounded-md bg-ink text-[13px] font-bold tracking-tight text-surface">qt</span>
			<h1 class="text-[17px] font-semibold">Sign in to quick-ticket</h1>
		</div>
		<label for="token" class="mt-5 block text-[13px] font-medium">API token</label>
		<input
			id="token"
			type="password"
			autocomplete="current-password"
			bind:value={token}
			placeholder="qt_..."
			class="mt-1.5 h-9 w-full rounded-md border border-hairline bg-transparent px-3 text-[13.5px] focus:border-signal focus:outline-none"
		/>
		<p class="mt-2 text-[12.5px] text-muted-ink">
			Mint one on the server with <code>qt admin create-token &lt;workspace&gt; &lt;you&gt; --scope admin</code>. A read
			token gives a view-only board.
		</p>
		{#if error}
			<p class="mt-3 text-[13px] text-destructive" role="alert">{error}</p>
		{/if}
		<Button type="submit" class="mt-5 w-full" disabled={!token.trim() || busy}>{busy ? 'Signing in...' : 'Sign in'}</Button>
	</form>
</div>
