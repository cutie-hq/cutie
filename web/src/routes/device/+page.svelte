<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { Button } from '$lib/components/ui/button';
	import { approveDevice, denyDevice, deviceRequest, whoAmI } from '$lib/backend/http';
	import { ApiError, type Scope } from '$lib/types';
	import type { DeviceInfo, Me } from '$lib/api/types';

	/*
	 * Approve a CLI sign-in (qt auth login): the terminal shows a link and a
	 * code; signed in here, the person checks it is theirs and approves. The
	 * CLI's next poll gets a token that acts as them. Signed out, this sends
	 * them through sign-in and back here with the code.
	 */

	const ORDER: Scope[] = ['read', 'write', 'admin'];

	let me = $state<Me | null>(null);
	let req = $state<DeviceInfo | null>(null);
	let error = $state('');
	let typed = $state('');
	let scope = $state<Scope>('write');
	let busy = $state(false);
	let done = $state<'approved' | 'denied' | null>(null);

	const code = $derived(page.url.searchParams.get('code')?.trim() ?? '');
	const allowed = $derived(me ? ORDER.slice(0, ORDER.indexOf(me.scope) + 1) : []);

	function fail(err: unknown) {
		if (err instanceof ApiError && err.code === 'unauthorized') {
			goto('/signin?next=' + encodeURIComponent(location.pathname + location.search));
			return;
		}
		error = !(err instanceof ApiError)
			? 'Could not reach the server.'
			: err.code === 'not_found'
				? 'This code has expired or was already used. Run qt auth login again for a new one.'
				: err.message;
	}

	$effect(() => {
		whoAmI()
			.then((m) => {
				me = m;
				scope = m.scope === 'read' ? 'read' : 'write';
			})
			.catch(fail);
	});

	$effect(() => {
		const c = code;
		if (!me || !c) return;
		req = null;
		error = '';
		done = null;
		deviceRequest(c)
			.then((d) => (req = d))
			.catch(fail);
	});

	function enter(e: Event) {
		e.preventDefault();
		if (typed.trim()) goto('/device?code=' + encodeURIComponent(typed.trim().toUpperCase()));
	}

	async function decide(approve: boolean) {
		if (!req || busy) return;
		busy = true;
		try {
			if (approve) await approveDevice(req.user_code, scope);
			else await denyDevice(req.user_code);
			done = approve ? 'approved' : 'denied';
		} catch (err) {
			fail(err);
		} finally {
			busy = false;
		}
	}

	const asked = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
</script>

<svelte:head><title>Sign in a device · quick-ticket</title></svelte:head>

<div class="flex min-h-dvh items-center justify-center px-4">
	<div class="w-full max-w-[420px] rounded-xl border border-hairline bg-surface p-6">
		<div class="flex items-center gap-3">
			<span class="flex size-9 items-center justify-center rounded-md bg-ink text-[13px] font-bold tracking-tight text-surface">qt</span>
			<h1 class="text-[17px] font-semibold">Sign in a device</h1>
		</div>

		{#if error}
			<p class="mt-4 text-[13px] text-destructive" role="alert">{error}</p>
		{/if}

		{#if !me}
			{#if !error}<p class="mt-4 text-[13px] text-muted-ink">Loading...</p>{/if}
		{:else if done}
			<h2 class="mt-5 text-[15px] font-semibold">{done === 'approved' ? 'Device signed in' : 'Sign-in denied'}</h2>
			<p class="mt-1.5 text-[13px] text-muted-ink">
				{done === 'approved'
					? 'Return to your terminal: qt is signed in as you. Revoke it any time in Settings → Agent tokens.'
					: 'Nothing was signed in. You can close this page.'}
			</p>
		{:else if !code}
			<form onsubmit={enter} class="mt-5">
				<label for="code" class="block text-[13px] font-medium">Code shown in your terminal</label>
				<input
					id="code"
					bind:value={typed}
					placeholder="ABCD-EFGH"
					autocomplete="off"
					spellcheck="false"
					class="mt-1.5 h-9 w-full rounded-md border border-hairline bg-transparent px-3 font-mono text-[14px] tracking-wider uppercase focus:border-signal focus:outline-none"
				/>
				<Button type="submit" class="mt-4 w-full" disabled={!typed.trim()}>Continue</Button>
			</form>
		{:else if req}
			<p class="mt-5 text-[13.5px]">
				<b>{req.device}</b> wants to use quick-ticket as you ({me.principal}) through <b>{req.client}</b>.
			</p>
			<div class="mt-4 rounded-lg border border-hairline px-4 py-3 text-center">
				<div class="font-mono text-[22px] font-semibold tracking-[0.15em]" aria-label="Code">{req.user_code}</div>
				<div class="mt-1 text-[12.5px] text-muted-ink">Check this matches the code in your terminal.</div>
			</div>
			<dl class="mt-4 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13px]">
				<dt class="text-muted-ink">Asked at</dt>
				<dd>{asked(req.created_at)}</dd>
				<dt class="text-muted-ink">From</dt>
				<dd class="font-mono text-[12.5px]">{req.ip}</dd>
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
			</dl>
			<p class="mt-3 text-[12.5px] text-muted-ink">
				If you didn’t just run <code>qt auth login</code>, deny it: someone may be trying to get access as you.
			</p>
			<div class="mt-5 flex gap-2">
				<Button class="flex-1" disabled={busy} onclick={() => decide(true)}>Approve</Button>
				<Button variant="outline" class="flex-1" disabled={busy} onclick={() => decide(false)}>Deny</Button>
			</div>
		{:else if !error}
			<p class="mt-4 text-[13px] text-muted-ink">Loading...</p>
		{/if}
	</div>
</div>
