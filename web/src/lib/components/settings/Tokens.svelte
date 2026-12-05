<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import ConfirmDialog from '$lib/components/ConfirmDialog.svelte';
	import { board } from '$lib/store.svelte';
	import { ago } from '$lib/utils';
	import type { Scope, TokenCreated, TokenInfo } from '$lib/types';
	import Plus from '@lucide/svelte/icons/plus';
	import Copy from '@lucide/svelte/icons/copy';
	import Trash from '@lucide/svelte/icons/trash-2';
	import RotateCw from '@lucide/svelte/icons/rotate-cw';

	/*
	 * Agent tokens. Everyone mints, lists, rotates and revokes their own (at
	 * most their own scope; the token acts as them). Admins can also see
	 * everyone's and mint a service token that acts as another principal.
	 * Minting and rotating take an SSO sign-in unless the server allows
	 * tokens to mint (board.canMint, T-169); revoking never does.
	 */
	/** rev: bumped when People or Sessions change who can sign in; onchange: after a revoke. */
	let { rev = 0, onchange }: { rev?: number; onchange?: () => void } = $props();

	const ORDER: Scope[] = ['read', 'write', 'admin'];
	const allowed = $derived(ORDER.slice(0, ORDER.indexOf(board.scope) + 1));

	let all = $state(false);
	let rows = $state<TokenInfo[] | null>(null);
	let name = $state('');
	let scope = $state<Scope>(board.scope === 'read' ? 'read' : 'write');
	let principal = $state('');
	let busy = $state(false);
	let minted = $state<TokenCreated | null>(null);
	let copied = $state(false);
	let revoking = $state<TokenInfo | null>(null);
	let confirmOpen = $state(false);
	let rotating = $state<TokenInfo | null>(null);
	let rotateOpen = $state(false);

	// The new token is shown once: if this browser's session ends meanwhile (it
	// signed in with the token just rotated), stay here until it is dismissed.
	$effect(() => {
		board.holdSignOut = minted !== null;
		return () => (board.holdSignOut = false);
	});

	/**
	 * Set when the token being revoked is a service principal's last credential: the server then removes the principal
	 * and unassigns its open tickets (`open` of them), and the dialog says so.
	 */
	let lastOf = $state<{ principal: string; open: number } | null>(null);

	// A device sign-in's token (qt auth login) lapses unused: past expires_at it no longer works.
	const active = $derived((rows ?? []).filter((t) => !t.revoked_at && !(t.expires_at && Date.parse(t.expires_at) <= Date.now())));

	/**
	 * Opens the revoke dialog. For an admin revoking a service principal's token (a current member with no invite, not
	 * them) it first checks whether any other credential is left: an unrevoked token (as the server counts them) or a
	 * CI trust policy.
	 */
	async function askRevoke(t: TokenInfo) {
		revoking = t;
		lastOf = null;
		const p = t.principal;
		if (board.isAdmin && p !== board.me && board.members.includes(p) && !board.people.find((x) => x.principal === p)?.email) {
			try {
				const [every, policies] = await Promise.all([board.backend.tokens(true), board.backend.ciPolicies()]);
				if (!every.some((x) => x.id !== t.id && x.principal === p && !x.revoked_at) && !policies.some((x) => x.principal === p)) {
					let open = 0;
					for (const k of board.tickets.values()) {
						const cat = k.assignee === p ? board.statusById.get(k.status_id)?.category : undefined;
						if (cat === 'todo' || cat === 'active') open++;
					}
					lastOf = { principal: p, open };
				}
			} catch {
				// unknown: the dialog states no consequence
			}
		}
		confirmOpen = true;
	}

	async function load() {
		try {
			rows = await board.backend.tokens(all);
		} catch (e) {
			board.fail(e);
		}
	}
	$effect(() => {
		void all;
		void rev;
		load();
	});

	async function mint(e: Event) {
		e.preventDefault();
		if (busy) return;
		busy = true;
		try {
			minted = await board.backend.mintToken({ scope, name: name.trim() || undefined, principal: principal.trim() || undefined });
			copied = false;
			name = '';
			principal = '';
			await load();
		} catch (err) {
			board.fail(err);
		} finally {
			busy = false;
		}
	}

	async function copy() {
		if (!minted) return;
		try {
			await navigator.clipboard.writeText(minted.token);
			copied = true;
		} catch {
			// clipboard refused: the field is selectable
		}
	}

	// The list is updated in place, not re-fetched: if this browser signed in
	// with the rotated token, its session has just ended, and the new token
	// must stay on screen to be copied.
	async function rotate(): Promise<boolean> {
		if (!rotating) return true;
		const old = rotating.id;
		try {
			minted = await board.backend.rotateToken(old);
			copied = false;
			const info = minted.info;
			rows = (rows ?? []).map((t) => (t.id === old ? info : t));
			return true;
		} catch (e) {
			board.fail(e);
			return false;
		}
	}

	async function revoke(): Promise<boolean> {
		if (!revoking) return true;
		try {
			await board.backend.revokeToken(revoking.id);
			await load();
			onchange?.();
			return true;
		} catch (e) {
			board.fail(e);
			return false;
		}
	}
</script>

<section id="tokens" class="mt-4 scroll-mt-4 rounded-lg border border-hairline bg-surface">
	<header class="flex flex-wrap items-start gap-3 border-b border-hairline px-5 py-4">
		<div class="min-w-0 flex-1">
			<h2 class="text-[15px] font-semibold">Agent tokens</h2>
			<p class="mt-1 max-w-[62ch] text-muted-ink">
				Tokens for your agents, CLIs and scripts. A token acts as you, so its work shows up under your name; revoke it here
				when the machine or agent is done with it.
			</p>
		</div>
		{#if board.isAdmin}
			<div class="flex rounded-md border border-hairline p-0.5 text-[12.5px]" role="group" aria-label="Whose tokens">
				<button class="rounded px-2 py-0.5 {all ? 'text-muted-ink' : 'bg-accent'}" aria-pressed={!all} onclick={() => (all = false)}>Yours</button>
				<button class="rounded px-2 py-0.5 {all ? 'bg-accent' : 'text-muted-ink'}" aria-pressed={all} onclick={() => (all = true)}>All</button>
			</div>
		{/if}
	</header>

	{#if !board.canMint}
		<p class="border-b border-hairline bg-accent/40 px-5 py-3 text-[13px]" role="note">
			Tokens are created from an SSO sign-in. You signed in with a token, so you can't create or rotate tokens here. An admin
			can run <code class="font-mono text-[12.5px]">qt admin token add</code> on the server.
		</p>
	{/if}

	{#if minted}
		<div class="border-b border-hairline bg-accent/40 px-5 py-3" role="status">
			<p class="text-[13px] font-medium">Copy the new token now: it is not shown again.</p>
			<div class="mt-2 flex items-center gap-2">
				<input
					readonly
					value={minted.token}
					onfocus={(e) => e.currentTarget.select()}
					class="h-8 min-w-0 flex-1 rounded-md border border-hairline bg-surface px-2 font-mono text-[12.5px]"
					aria-label="New token"
				/>
				<Button size="sm" variant="ghost" onclick={copy}><Copy class="size-3.5" /> {copied ? 'Copied' : 'Copy'}</Button>
				<Button size="sm" variant="ghost" onclick={() => (minted = null)}>Done</Button>
			</div>
		</div>
	{/if}

	{#if rows === null}
		<p class="px-5 py-3 text-muted-ink">Loading...</p>
	{:else if !active.length}
		<p class="px-5 py-3 text-muted-ink">{all ? 'No active tokens in this workspace.' : 'You have no tokens yet.'}</p>
	{:else}
		<div class="overflow-x-auto">
			<table class="w-full min-w-[560px] text-left">
				<thead class="text-[12px] text-muted-ink">
					<tr class="border-b border-hairline">
						<th class="px-5 py-2 font-medium">Name</th>
						<th class="px-2 py-2 font-medium">Acts as</th>
						<th class="px-2 py-2 font-medium">Scope</th>
						{#if all}<th class="px-2 py-2 font-medium">Owner</th>{/if}
						<th class="px-2 py-2 text-right font-medium">Created</th>
						<th class="w-20 px-5"></th>
					</tr>
				</thead>
				<tbody>
					{#each active as t (t.id)}
						<tr class="border-b border-hairline/70 last:border-0">
							<td class="px-5 py-1.5">{t.name ?? ''}<span class="ml-2 font-mono text-[12px] text-muted-ink">{t.id}</span></td>
							<td class="px-2 py-1.5">{t.principal}</td>
							<td class="px-2 py-1.5">{t.scope}</td>
							{#if all}<td class="px-2 py-1.5 {t.owner ? '' : 'text-muted-ink'}">{t.owner ?? 'server'}</td>{/if}
							<td class="tnum px-2 py-1.5 text-right text-muted-ink" title={t.created_at}>{ago(t.created_at)}</td>
							<td class="whitespace-nowrap px-5 py-1.5 text-right">
								<!-- Device sign-in and MCP-client tokens (the ones with expires_at) are replaced by their own flows. -->
								{#if !t.expires_at && board.canMint}
									<button
										class="rounded p-1 text-muted-ink hover:bg-accent hover:text-ink"
										title="Rotate: a new secret, same principal and scope"
										aria-label="Rotate {t.name || t.id}"
										onclick={() => ((rotating = t), (rotateOpen = true))}><RotateCw class="size-3.5" /></button
									>
								{/if}
								<button
									class="rounded p-1 text-muted-ink hover:bg-accent hover:text-destructive"
									title="Revoke"
									aria-label="Revoke {t.name || t.id}"
									onclick={() => askRevoke(t)}><Trash class="size-3.5" /></button
								>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}

	{#if board.canMint}
	<footer class="border-t border-hairline px-5 py-3">
		<form class="flex flex-wrap items-center gap-2" onsubmit={mint}>
			<input bind:value={name} placeholder="Name, e.g. laptop" maxlength={64} class="h-8 w-48 rounded-md border border-hairline bg-surface px-2 focus:border-signal focus:outline-none" aria-label="New token's name" />
			<select bind:value={scope} class="h-8 rounded-md border border-hairline bg-surface px-2" aria-label="New token's scope">
				{#each allowed as s (s)}<option value={s}>{s}</option>{/each}
			</select>
			{#if board.isAdmin}
				<input
					bind:value={principal}
					placeholder="Acts as (default: you)"
					maxlength={64}
					title="Name another principal for a service token, e.g. ci-bot"
					class="h-8 w-48 rounded-md border border-hairline bg-surface px-2 focus:border-signal focus:outline-none"
					aria-label="New token acts as"
				/>
			{/if}
			<Button type="submit" variant="ghost" size="sm" disabled={busy}><Plus class="size-4" /> Mint token</Button>
		</form>
	</footer>
	{/if}
</section>

<ConfirmDialog
	bind:open={rotateOpen}
	title="Rotate {rotating?.name || rotating?.id || 'token'}?"
	description="You get a new token for the same principal and scope, shown once. The old one stops working at once, and so do sign-ins made with it. Anything using it must switch to the new one."
	confirmLabel="Rotate token"
	onconfirm={rotate}
/>

<ConfirmDialog
	bind:open={confirmOpen}
	title="Revoke {revoking?.name || revoking?.id || 'token'}?"
	description="Anything using it stops working at once, and so do sign-ins made with it. A service principal left with no credential leaves the workspace. This cannot be undone."
	confirmLabel="Revoke token"
	onconfirm={revoke}
>
	{#if lastOf}
		{@const p = lastOf.principal}
		<p class="text-[13px]">
			{#if lastOf.open}
				This is {p}’s last credential: {p} will be removed and {lastOf.open} open {lastOf.open === 1 ? 'ticket' : 'tickets'} unassigned. To
				reassign them instead, use People → Remove.
			{:else}
				This is {p}’s last credential: {p} will be removed from the workspace.
			{/if}
		</p>
	{/if}
</ConfirmDialog>
