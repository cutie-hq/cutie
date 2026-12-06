<!--
	CI jobs (admin, T-166): the API's /v1/ci/policies as a settings section.
	Jobs sign in with their provider's job token, so no secret is stored in
	CI. There is no PATCH: a rule is removed and added again. Removing one
	works like revoking a token (T-162): its live CI tokens stop, and a
	principal it leaves with no credential is removed from the workspace.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import type { CIPolicy, CIPolicyInput } from '$lib/types';
	import { Button } from '$lib/components/ui/button';
	import Panel from './Panel.svelte';
	import CIPolicyForm from './CIPolicyForm.svelte';
	import * as kit from '$lib/components/mobile/kit';
	import Plus from '@lucide/svelte/icons/plus';
	import { toast } from 'svelte-sonner';
	import { phone } from '$lib/phone.svelte';
	import Screen from '$lib/components/mobile/settings/Screen.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';

	/** onchange: after a removal, which can remove a member and end their tokens. */
	let { onchange }: { onchange?: () => void } = $props();

	let rows = $state<CIPolicy[] | null>(null);
	let sel = $state<CIPolicy | null>(null);
	let adding = $state(false);
	let busy = $state(false);
	/** Whether removing `sel` leaves its principal with no credential, and how many open tickets it holds. */
	let lastOf = $state<{ open: number } | null | undefined>(undefined);

	async function load() {
		try {
			rows = await board.backend.ciPolicies();
		} catch (e) {
			board.fail(e);
		}
	}
	$effect(() => {
		load();
	});

	const provider = (p: CIPolicy) =>
		p.issuer === 'https://gitlab.com' ? 'GitLab' : p.issuer === 'https://token.actions.githubusercontent.com' ? 'GitHub' : p.issuer.replace(/^https?:\/\//, '');

	/*
	 * As Revoke works it out for a token: a principal with no invite, other
	 * than me, with no other unrevoked token or CI rule, is removed with this
	 * rule.
	 */
	async function open(p: CIPolicy) {
		sel = p;
		lastOf = undefined;
		const who = p.principal;
		if (who === board.me || board.people.find((x) => x.principal === who)?.email) {
			lastOf = null;
			return;
		}
		try {
			const [every, policies] = await Promise.all([board.backend.tokens(true), board.backend.ciPolicies()]);
			// Another rule was opened meanwhile: its own lookup answers for it.
			if (sel !== p) return;
			if (every.some((t) => t.principal === who && !t.revoked_at) || policies.some((x) => x.id !== p.id && x.principal === who)) {
				lastOf = null;
				return;
			}
			let open = 0;
			for (const k of board.tickets.values()) {
				const cat = k.assignee === who ? board.statusById.get(k.status_id)?.category : undefined;
				if (cat === 'todo' || cat === 'active') open++;
			}
			lastOf = { open };
		} catch {
			if (sel === p) lastOf = null;
		}
	}

	async function add(v: CIPolicyInput) {
		if (busy) return;
		busy = true;
		try {
			await board.backend.createCIPolicy(v);
			adding = false;
			toast(`${v.principal} can now sign in from CI`);
			await load();
		} catch (e) {
			board.fail(e);
		} finally {
			busy = false;
		}
	}

	async function remove() {
		if (!sel || busy) return;
		busy = true;
		try {
			await board.backend.deleteCIPolicy(sel.id);
			toast(`Removed the CI rule for ${sel.principal}`);
			sel = null;
			await load();
			onchange?.();
		} catch (e) {
			board.fail(e);
		} finally {
			busy = false;
		}
	}
</script>

{#if phone.current}
	<Screen title="CI jobs" intro="Jobs sign in with their provider’s job token, so no secret is stored in CI. Each rule says which jobs, and who they act as.">
		{#snippet action()}<button class={kit.action} onclick={() => (adding = true)}>Add rule</button>{/snippet}
		{#if rows === null}
			<p class={kit.hint}>Loading...</p>
		{:else if !rows.length}
			<p class={kit.hint}>No CI jobs are trusted yet.</p>
		{:else}
			<div class={kit.rows}>
				{#each rows as p (p.id)}
					<button class={kit.row} onclick={() => open(p)} aria-label="CI rule for {p.principal}">
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="font-semibold">{p.principal}</span>
							<span class="truncate text-[14px] text-muted-ink">{provider(p)} <span class="font-mono text-[13px]">{p.subject}</span></span>
						</span>
						<span class="rounded-md bg-muted px-2 py-0.5 text-[13px]">{p.scope}</span>
						<ChevronRight class="size-4 shrink-0 text-muted-ink" />
					</button>
				{/each}
			</div>
			<p class="mt-3 {kit.hint}">Tokens from CI last 15 minutes and can’t mint other tokens.</p>
		{/if}
	</Screen>
{:else}
	<section id="ci" class="mt-4 scroll-mt-4 rounded-lg border border-hairline bg-surface">
		<header class="flex flex-wrap items-start gap-3 border-b border-hairline px-5 py-4">
			<div class="min-w-0 flex-1">
				<h2 class="text-[15px] font-semibold">CI jobs</h2>
				<p class="mt-1 max-w-[62ch] text-muted-ink">
					Jobs sign in with their provider’s job token, so no secret is stored in CI. Each rule says which jobs, and who they
					act as. Tokens from CI last 15 minutes and can’t mint other tokens.
				</p>
			</div>
			<Button variant="ghost" size="sm" onclick={() => (adding = true)}><Plus class="size-4" /> Add rule</Button>
		</header>
		{#if rows === null}
			<p class="px-5 py-3 text-muted-ink">Loading...</p>
		{:else if !rows.length}
			<p class="px-5 py-3 text-muted-ink">No CI jobs are trusted yet.</p>
		{:else}
			<ul>
				{#each rows as p (p.id)}
					<li class="border-b border-hairline/70 last:border-0">
						<button class="flex w-full items-center gap-3 px-5 py-2 text-left hover:bg-accent/60" onclick={() => open(p)} aria-label="CI rule for {p.principal}">
							<span class="min-w-0 flex-1">
								<span class="block font-medium">{p.principal}</span>
								<span class="block truncate text-[12.5px] text-muted-ink"
									>{provider(p)} <span class="font-mono">{p.subject}</span></span
								>
							</span>
							<span class="rounded-md bg-muted px-2 py-0.5 text-[13px]">{p.scope}</span>
						</button>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/if}

<Panel open={adding} label="Trust CI jobs" onclose={() => (adding = false)}>
	<h2 class="mb-4 text-[22px] leading-tight font-bold">Trust CI jobs</h2>
	<CIPolicyForm {busy} onsubmit={add} />
</Panel>

<Panel open={sel !== null} label="CI rule for {sel?.principal ?? ''}" onclose={() => (sel = null)}>
	{#if sel}
		<h2 class="text-[22px] leading-tight font-bold">{sel.principal}</h2>
		<dl class="mt-3.5 {kit.dl}">
			<dt class="text-muted-ink">Provider</dt><dd>{provider(sel)}</dd>
			<dt class="text-muted-ink">Which jobs</dt><dd class="font-mono text-[14px] break-all">{sel.subject}</dd>
			{#if sel.claims && Object.keys(sel.claims).length}
				<dt class="text-muted-ink">Also needs</dt>
				<dd class="font-mono text-[14px] break-all">
					{#each Object.entries(sel.claims) as [k, v] (k)}<span class="block">{k} = {v}</span>{/each}
				</dd>
			{/if}
			<dt class="text-muted-ink">Audience</dt><dd class="break-all">{sel.audience}</dd>
			<dt class="text-muted-ink">Acts as</dt><dd>{sel.principal}, {sel.scope}</dd>
			<dt class="text-muted-ink">Added</dt><dd>{sel.created_by ? `by ${sel.created_by}, ` : ''}{new Date(sel.created_at).toLocaleDateString()}</dd>
		</dl>
		<div class="mt-4 {kit.warn}">
			<strong class="font-semibold">Remove this rule?</strong> Matching jobs can no longer sign in, and tokens they hold stop working
			now.
			{#if lastOf === undefined}
				…
			{:else if lastOf}
				This is {sel.principal}’s last credential: {sel.principal} will be removed{lastOf.open
					? ` and ${lastOf.open} open ${lastOf.open === 1 ? 'ticket' : 'tickets'} unassigned`
					: ' from the workspace'}.
			{:else}
				{sel.principal} stays a member.
			{/if}
		</div>
		<p class="mt-2 {kit.hint}">To change a rule, remove it and add a new one.</p>
		<div class="mt-4 flex flex-col gap-2.5">
			<button class={kit.danger} disabled={busy || lastOf === undefined} onclick={remove}>Remove rule</button>
			<button class={kit.secondary} onclick={() => (sel = null)}>Cancel</button>
		</div>
	{/if}
</Panel>
