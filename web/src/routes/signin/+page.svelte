<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { signIn } from '$lib/backend/http';
	import { ApiError } from '$lib/types';

	let token = $state('');
	let error = $state('');
	let busy = $state(false);

	async function submit(e: Event) {
		e.preventDefault();
		if (!token.trim() || busy) return;
		busy = true;
		error = '';
		try {
			await signIn(token.trim());
			// A full load, so the board boots with the new session.
			location.assign('/board');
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
