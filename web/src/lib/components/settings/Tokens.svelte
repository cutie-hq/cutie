<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import ConfirmDialog from '$lib/components/ConfirmDialog.svelte';
	import MintHelp from '$lib/components/MintHelp.svelte';
	import { board } from '$lib/store.svelte';
	import { ago } from '$lib/utils';
	import type { Scope, TokenCreated, TokenInfo } from '$lib/types';
	import Plus from '@lucide/svelte/icons/plus';
	import Copy from '@lucide/svelte/icons/copy';
	import Trash from '@lucide/svelte/icons/trash-2';
	import RotateCw from '@lucide/svelte/icons/rotate-cw';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import Info from '@lucide/svelte/icons/info';
	import { toast } from 'svelte-sonner';
	import { phone } from '$lib/phone.svelte';
	import BottomSheet from '$lib/components/mobile/BottomSheet.svelte';
	import Screen from '$lib/components/mobile/settings/Screen.svelte';
	import SecretReveal from './SecretReveal.svelte';
	import * as kit from '$lib/components/mobile/kit';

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
	async function askRevoke(t: TokenInfo, dialog = true) {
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
		if (dialog) confirmOpen = true;
	}

	/*
	 * Phone (T-166): rows instead of the table, and one sheet that steps from
	 * a token's details, to the Rotate or Revoke confirmation, to the new
	 * secret. The secret's step can't be swiped away. Same calls as desktop.
	 */
	let step = $state<'details' | 'rotate' | 'revoke' | 'mint' | null>(null);
	let sel = $state<TokenInfo | null>(null);
	/** What the reveal step is for: a rotation (the old token's title) or a mint. */
	let revealFor = $state<string | null>(null);
	const titleOf = (t: TokenInfo) => t.name || 'unnamed';
	const canRotate = (t: TokenInfo) => !t.expires_at && board.canMint;
	function pick(t: TokenInfo) {
		sel = t;
		step = 'details';
	}
	async function phoneRevoke() {
		if (!sel) return;
		await askRevoke(sel, false);
		step = 'revoke';
	}
	async function phoneRotate() {
		if (!sel || busy) return;
		rotating = sel;
		busy = true;
		const ok = await rotate();
		busy = false;
		if (ok) {
			revealFor = titleOf(sel);
			step = null;
		}
	}
	async function phoneRevokeConfirm() {
		if (!sel || busy) return;
		busy = true;
		const ok = await revoke();
		busy = false;
		if (ok) {
			toast(`Revoked ${titleOf(sel)}`);
			step = null;
			sel = null;
		}
	}
	async function phoneMint(e: Event) {
		await mint(e);
		if (minted) {
			revealFor = null;
			step = null;
		}
	}
	function revealDone() {
		const what = revealFor;
		minted = null;
		sel = null;
		if (what && board.link !== 'signed-out') toast(`Rotated ${what}. The old secret no longer works.`);
	}
	const scopePill = (sc: Scope) =>
		sc === 'admin' ? 'bg-primary text-primary-foreground' : sc === 'write' ? 'bg-signal-wash text-signal' : 'bg-muted text-muted-ink';
	const short = (iso: string) => {
		const a = ago(iso);
		return a === 'now' ? 'now' : a;
	};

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

{#if phone.current}
	<Screen title="Agent tokens" intro="For your agents, CLIs and scripts. A token acts as you unless it names another principal.">
		<div class="flex gap-2.5">
			{#if board.isAdmin}
				<div class="{kit.seg} flex-1 grid-cols-2" role="group" aria-label="Whose tokens">
					<button class="{kit.segOpt} brut:h-11" aria-pressed={!all} onclick={() => (all = false)}>Yours</button>
					<button class="{kit.segOpt} brut:h-11" aria-pressed={all} onclick={() => (all = true)}>Everyone’s</button>
				</div>
			{/if}
			{#if board.canMint}
				<button class="{kit.action} h-11 {board.isAdmin ? '' : 'ml-auto'}" onclick={() => (step = 'mint')}>New token</button>
			{/if}
		</div>
		{#if !board.canMint}
			<div class="mt-3 rounded-[14px] bg-accent px-4 py-3"><MintHelp workspace={board.workspace} principal={board.me} /></div>
		{/if}
		<div class="mt-4">
			{#if rows === null}
				<p class={kit.hint}>Loading...</p>
			{:else if !active.length}
				<p class={kit.hint}>{all ? 'No active tokens in this workspace.' : 'You have no tokens yet.'}</p>
			{:else}
				<div class={kit.rows}>
					{#each active as t (t.id)}
						{@const note = t.expires_at ? 'sign-in token' : t.owner && t.owner !== board.me ? `${t.owner}’s` : !t.owner ? 'server' : ''}
						<button class="{kit.row} min-h-[66px]" onclick={() => pick(t)} aria-label="Token {titleOf(t)}, acts as {t.principal}, {t.scope}">
							<span class="flex min-w-0 flex-1 flex-col gap-0.5">
								<span class="flex min-w-0 items-baseline gap-2">
									<span class="truncate font-semibold" class:text-muted-ink={!t.name}>{titleOf(t)}</span>
									{#if note}<span class="shrink-0 text-[13px] text-muted-ink">{note}</span>{/if}
								</span>
								<span class="flex gap-2.5 text-[14px] whitespace-nowrap text-muted-ink">
									<span class="truncate">acts as <span class="text-ink">{t.principal}</span></span>
									<span class="font-mono text-[13px]">{t.id.slice(0, 6)}</span>
								</span>
							</span>
							<span class="rounded-md px-2 py-0.5 text-[13px] font-medium {scopePill(t.scope)}">{t.scope}</span>
							<span class="tnum w-8 text-right text-[13px] text-muted-ink">{short(t.created_at)}</span>
							<ChevronRight class="size-4 shrink-0 text-muted-ink" />
						</button>
					{/each}
				</div>
			{/if}
		</div>
	</Screen>

	<BottomSheet open={step !== null && (step === 'mint' || sel !== null)} onclose={() => ((step = null), (sel = null))} label={step === 'mint' ? 'New token' : sel ? titleOf(sel) : ''}>
		{#if step === 'mint'}
			<h2 class="text-[24px] leading-tight font-bold">New token</h2>
			<form class="mt-4 flex flex-col gap-4" onsubmit={phoneMint}>
				<label class={kit.field}>
					Name
					<input bind:value={name} placeholder="laptop, ci-runner" maxlength={64} autocapitalize="none" class={kit.input} />
				</label>
				<div>
					<span id="mscope-l" class="mb-1.5 block text-[15px] font-medium">Scope</span>
					<div role="radiogroup" aria-labelledby="mscope-l" class="{kit.seg} grid-cols-3">
						{#each ORDER as sc (sc)}
							<button type="button" role="radio" aria-checked={scope === sc} disabled={!allowed.includes(sc)} class="{kit.segOpt} disabled:text-muted-ink/50" onclick={() => (scope = sc)}>{sc}</button>
						{/each}
					</div>
					<span class="mt-1.5 block {kit.hint}">
						{{ read: 'Reads the board. Can’t change tickets.', write: 'Claims, updates and completes tickets.', admin: 'Everything, including people and tokens.' }[scope]}
					</span>
				</div>
				{#if board.isAdmin}
					<label class={kit.field}>
						Acts as
						<input bind:value={principal} placeholder="you ({board.me})" maxlength={64} autocapitalize="none" class={kit.input} />
						<span class={kit.hint}>Admins can name a service, such as ci-bot, so its work shows under that name.</span>
					</label>
				{/if}
				<button type="submit" class={kit.primary} disabled={busy}>Mint token</button>
			</form>
		{:else if sel && step === 'details'}
			<h2 class="text-[24px] leading-tight font-bold">{titleOf(sel)}</h2>
			<dl class="mt-3.5 {kit.dl}">
				<dt class="text-muted-ink">Acts as</dt><dd>{sel.principal}</dd>
				<dt class="text-muted-ink">Scope</dt><dd>{sel.scope}</dd>
				<dt class="text-muted-ink">Owner</dt><dd>{sel.owner ?? 'the server (qt admin)'}</dd>
				<dt class="text-muted-ink">Created</dt><dd>{new Date(sel.created_at).toLocaleDateString()}</dd>
				<dt class="text-muted-ink">Id</dt><dd class="font-mono text-[14px]">{sel.id}</dd>
				{#if sel.expires_at}<dt class="text-muted-ink">Lapses</dt><dd>{new Date(sel.expires_at).toLocaleDateString()}, if unused</dd>{/if}
			</dl>
			<div class="mt-5 flex flex-col gap-2.5">
				{#if canRotate(sel)}
					<button class="flex items-start gap-3.5 rounded-xl border border-hairline px-4 py-3.5 text-left" onclick={() => (step = 'rotate')}>
						<RotateCw class="mt-0.5 size-[22px] shrink-0 text-signal" />
						<span><span class="block font-semibold">Rotate</span><span class="block {kit.hint}">A new secret for the same principal and scope. Use it when a token may have leaked.</span></span>
					</button>
				{:else if sel.expires_at}
					<div class="flex gap-3.5 rounded-xl bg-muted px-4 py-3.5 text-[14px] text-muted-ink">
						<Info class="size-[22px] shrink-0" />
						<span>Sign-in tokens from <code class="font-mono">qt auth login</code> or an MCP client aren’t rotated: sign in again on that device, or reconnect the client, to replace it.</span>
					</div>
				{/if}
				<button class="flex items-start gap-3.5 rounded-xl border border-hairline px-4 py-3.5 text-left" onclick={phoneRevoke}>
					<Trash class="mt-0.5 size-[22px] shrink-0 text-destructive" />
					<span><span class="block font-semibold text-destructive">Revoke</span><span class="block {kit.hint}">Ends it now. Anything using it stops working.</span></span>
				</button>
			</div>
		{:else if sel && step === 'rotate'}
			<h2 class="text-[24px] leading-tight font-bold">Rotate {titleOf(sel)}?</h2>
			<ul class="mt-4 flex flex-col gap-3 text-[15px]">
				<li class="flex gap-3"><span class="mt-[7px] size-2 shrink-0 rounded-full bg-destructive"></span><span><strong class="font-semibold">The current secret stops working now.</strong> Update anything that uses it.</span></li>
				<li class="flex gap-3"><span class="mt-[7px] size-2 shrink-0 rounded-full bg-destructive"></span><span>Browser sign-ins made with it end.</span></li>
				<li class="flex gap-3"><span class="mt-[7px] size-2 shrink-0 rounded-full bg-[var(--cat-done)]"></span><span>{sel.principal} keeps its scope, membership, tickets and leases.</span></li>
			</ul>
			<div class="mt-6 flex flex-col gap-2.5">
				<button class={kit.primary} disabled={busy} onclick={phoneRotate}>Rotate token</button>
				<button class={kit.secondary} onclick={() => (step = 'details')}>Back</button>
			</div>
		{:else if sel && step === 'revoke'}
			<h2 class="text-[24px] leading-tight font-bold">Revoke {titleOf(sel)}?</h2>
			<ul class="mt-4 flex flex-col gap-3 text-[15px]">
				<li class="flex gap-3"><span class="mt-[7px] size-2 shrink-0 rounded-full bg-destructive"></span><span><strong class="font-semibold">Anything using it stops working now.</strong></span></li>
				<li class="flex gap-3"><span class="mt-[7px] size-2 shrink-0 rounded-full bg-destructive"></span><span>Sign-ins made with it end.</span></li>
				<li class="flex gap-3"><span class="mt-[7px] size-2 shrink-0 rounded-full bg-destructive"></span><span>It can’t be undone.</span></li>
			</ul>
			{#if lastOf}
				{@const p = lastOf.principal}
				<p class="mt-4 {kit.warn}">
					{#if lastOf.open}
						This is {p}’s last credential: {p} will be removed and {lastOf.open} open {lastOf.open === 1 ? 'ticket' : 'tickets'} unassigned. To reassign them instead, use People → Remove.
					{:else}
						This is {p}’s last credential: {p} will be removed from the workspace.
					{/if}
				</p>
			{:else if canRotate(sel)}
				<p class="mt-4 rounded-xl bg-muted px-3.5 py-3 text-[14px] text-muted-ink">Replacing a leaked token? Rotate keeps {sel.principal} working with a new secret.</p>
			{/if}
			<div class="mt-5 flex flex-col gap-2.5">
				<button class={kit.danger} disabled={busy} onclick={phoneRevokeConfirm}>Revoke token</button>
				{#if canRotate(sel)}<button class={kit.secondary} onclick={() => (step = 'rotate')}>Rotate instead</button>{/if}
				<button class="h-11 text-[16px] text-signal" onclick={() => (step = 'details')}>Back</button>
			</div>
		{/if}
	</BottomSheet>

	<BottomSheet open={minted !== null} label={revealFor ? `New secret for ${revealFor}` : 'Your new token'} dismissable={false}>
		{#if minted}
			<SecretReveal
				title={revealFor ? `New secret for ${revealFor}` : 'Your new token'}
				secret={minted.token}
				meta={revealFor
					? `New id ${minted.info.id}. The old one no longer works.`
					: `Acts as ${minted.info.principal}, ${minted.info.scope} scope.`}
				doneLabel={board.link === 'signed-out' ? 'Done, sign in again' : 'Done'}
				ondone={revealDone}
			>
				{#snippet before()}
					{#if board.link === 'signed-out'}
						<div class="mb-4 rounded-xl bg-expiring/15 px-3.5 py-3 text-[14px]">
							This browser signed in with {revealFor ?? 'that token'}, so its sign-in has ended. Copy the new token first; you’ll sign in again after.
						</div>
					{/if}
				{/snippet}
			</SecretReveal>
		{/if}
	</BottomSheet>
{:else}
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
				<div class="flex rounded-md border border-hairline p-0.5 brut:p-0 text-[12.5px]" role="group" aria-label="Whose tokens">
					<button class="rounded px-2 py-0.5 {all ? 'text-muted-ink' : 'bg-accent'}" aria-pressed={!all} onclick={() => (all = false)}>Yours</button>
					<button class="rounded px-2 py-0.5 {all ? 'bg-accent' : 'text-muted-ink'}" aria-pressed={all} onclick={() => (all = true)}>All</button>
				</div>
			{/if}
		</header>

		{#if !board.canMint}
			<div class="border-b border-hairline bg-accent/40 px-5 py-3">
				<MintHelp workspace={board.workspace} principal={board.me} />
			</div>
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
{/if}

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
