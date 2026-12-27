<script lang="ts">
	import type { Snippet } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { Button } from '$lib/components/ui/button';
	import ApproveCard from '$lib/components/ApproveCard.svelte';
	import { approveDevice, denyDevice, deviceRequest, whoAmI } from '$lib/backend/http';
	import { ApiError, type Scope } from '$lib/types';
	import type { DeviceInfo, Me } from '$lib/api/types';
	import { demo } from '$lib/demo';

	/*
	 * Approve a CLI sign-in (qt auth login): the terminal shows a link and a
	 * code; signed in here, the person checks it is theirs and approves. The
	 * CLI's next poll gets a token that acts as them. Signed out, this sends
	 * them through sign-in and back here with the code.
	 */

	let me = $state<Me | null>(null);
	let req = $state<DeviceInfo | null>(null);
	let error = $state('');
	let typed = $state('');
	let scope = $state<Scope>('write');
	let busy = $state(false);
	let done = $state<'approved' | 'denied' | null>(null);

	const code = $derived(page.url.searchParams.get('code')?.trim() ?? '');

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
		// The live demo (T-259) has no server to sign in to or approve on.
		if (demo) return void goto('/board', { replaceState: true });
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

	const outcome = $derived(
		done === 'approved'
			? { title: 'Device signed in', text: 'Return to your terminal: qt is signed in as you. Revoke it any time in Settings → Agent tokens.' }
			: done === 'denied'
				? { title: 'Sign-in denied', text: 'Nothing was signed in. You can close this page.' }
				: null
	);

	const asked = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
</script>

<svelte:head><title>Sign in a device · cutie</title></svelte:head>

{#snippet codeEntry()}
	<form onsubmit={enter} class="mt-5 max-md:flex max-md:flex-1 max-md:flex-col">
		<label for="code" class="block text-[13px] font-medium max-md:text-[15px]">Code shown in your terminal</label>
		<input
			id="code"
			bind:value={typed}
			placeholder="ABCD-EFGH"
			autocomplete="off"
			spellcheck="false"
			autocapitalize="characters"
			class="mt-1.5 h-9 w-full rounded-md border border-hairline bg-transparent px-3 font-mono text-[14px] tracking-wider uppercase focus:border-signal focus:outline-none max-md:h-[60px] max-md:rounded-xl max-md:text-[24px] max-md:tracking-[0.15em]"
		/>
		<Button type="submit" class="mt-4 w-full max-md:mt-auto max-md:h-[52px] max-md:text-[16px]" disabled={!typed.trim()}>Continue</Button>
	</form>
{/snippet}

{#snippet details(access: Snippet)}
	{#if req && me}
		<p class="mt-5 text-[13.5px]">
			<b>{req.device}</b> wants to use cutie as you ({me.principal}) through <b>{req.client}</b>.
		</p>
		<div class="mt-4 rounded-lg border border-hairline px-4 py-3 text-center">
			<div class="font-mono text-[22px] font-semibold tracking-[0.15em]" aria-label="Code">{req.user_code}</div>
			<div class="mt-1 text-[12.5px] text-muted-ink">Check this matches the code in your terminal.</div>
		</div>
		<dl class="mt-4 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13px]">
			<dt class="text-muted-ink">Asked at</dt>
			<dd>{asked(req.created_at)}</dd>
			<dt class="text-muted-ink">From</dt>
			<dd class="min-w-0 font-mono text-[12.5px] break-all">{req.ip}</dd>
			{@render access()}
		</dl>
		<p class="mt-3 text-[12.5px] text-muted-ink">
			If you didn’t just run <code>qt auth login</code>, deny it: someone may be trying to get access as you.
		</p>
	{/if}
{/snippet}

<ApproveCard
	title="Sign in a device"
	{me}
	{error}
	{busy}
	done={outcome}
	bind:scope
	entry={code ? undefined : codeEntry}
	request={req ? details : undefined}
	onapprove={() => decide(true)}
	ondeny={() => decide(false)}
/>
