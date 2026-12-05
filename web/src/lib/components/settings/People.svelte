<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import ConfirmDialog from '$lib/components/ConfirmDialog.svelte';
	import { board } from '$lib/store.svelte';
	import { ago } from '$lib/utils';
	import type { Identity, Scope } from '$lib/types';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash from '@lucide/svelte/icons/trash-2';

	/*
	 * People invited to sign in through the identity provider (admin). The
	 * first sign-in with an invited email binds their provider account.
	 */
	/** onchange: after a removal, which revokes their tokens and sessions. */
	let { onchange }: { onchange?: () => void } = $props();
	let rows = $state<Identity[] | null>(null);
	let email = $state('');
	let principal = $state('');
	let principalEdited = $state(false);
	let scope = $state<Scope>('write');
	let busy = $state(false);
	let removing = $state<Identity | null>(null);
	let confirmOpen = $state(false);
	/** A member with no invite (a service principal like ci-bot, or root) being removed. */
	let removingMember = $state<string | null>(null);
	let memberConfirmOpen = $state(false);
	/** Who takes over the removed one's open tickets: "" unassigns them. */
	let transferTo = $state('');
	/** Current members who can take over from whoever is being removed. */
	const leaving = $derived(confirmOpen ? removing?.principal : memberConfirmOpen ? removingMember : null);
	const heirs = $derived(board.members.filter((m) => m !== leaving));
	/** Current members who have no invite: they act through tokens only. */
	const services = $derived(
		rows === null ? [] : board.people.filter((p) => !p.former && !rows!.some((r) => r.principal === p.principal)).map((p) => p.principal)
	);

	/** A principal from the email's local part: a-z 0-9 - _ . only. */
	const fromEmail = (e: string) =>
		e
			.split('@')[0]
			.toLowerCase()
			.replace(/[^a-z0-9._-]+/g, '-')
			.replace(/^-+|-+$/g, '')
			.slice(0, 64);
	$effect(() => {
		if (!principalEdited) principal = fromEmail(email);
	});
	const valid = $derived(/^[^@\s]+@[^@\s]+$/.test(email.trim()) && /^[a-z0-9._-]{1,64}$/.test(principal));

	async function load() {
		try {
			rows = await board.backend.identities();
		} catch (e) {
			board.fail(e);
		}
	}
	$effect(() => {
		load();
	});

	async function invite(e: Event) {
		e.preventDefault();
		if (!valid || busy) return;
		busy = true;
		try {
			await board.backend.invite({ email: email.trim(), principal, scope });
			email = '';
			principalEdited = false;
			await load();
		} catch (err) {
			board.fail(err);
		} finally {
			busy = false;
		}
	}

	async function removeMember(): Promise<boolean> {
		if (!removingMember) return true;
		try {
			await board.backend.removeMember(removingMember, transferTo || undefined);
			onchange?.();
			return true;
		} catch (e) {
			board.fail(e);
			return false;
		}
	}

	async function remove(): Promise<boolean> {
		if (!removing) return true;
		try {
			await board.backend.removeIdentity(removing.id, transferTo || undefined);
			await load();
			onchange?.();
			return true;
		} catch (e) {
			board.fail(e);
			return false;
		}
	}
</script>

<section id="people" class="mt-4 scroll-mt-4 rounded-lg border border-hairline bg-surface">
	<header class="border-b border-hairline px-5 py-4">
		<h2 class="text-[15px] font-semibold">People</h2>
		<p class="mt-1 max-w-[62ch] text-muted-ink">
			Invite someone by the email their identity provider vouches for. Their first sign-in links their account; anyone not
			invited is turned away.
		</p>
	</header>
	{#if rows === null}
		<p class="px-5 py-3 text-muted-ink">Loading...</p>
	{:else if !rows.length}
		<p class="px-5 py-3 text-muted-ink">No one is invited yet.</p>
	{:else}
		<div class="overflow-x-auto">
			<table class="w-full min-w-[560px] text-left">
				<thead class="text-[12px] text-muted-ink">
					<tr class="border-b border-hairline">
						<th class="px-5 py-2 font-medium">Email</th>
						<th class="px-2 py-2 font-medium">Principal</th>
						<th class="px-2 py-2 font-medium">Scope</th>
						<th class="px-2 py-2 font-medium">Status</th>
						<th class="w-12 px-5"></th>
					</tr>
				</thead>
				<tbody>
					{#each rows as p (p.id)}
						<tr class="border-b border-hairline/70 last:border-0">
							<td class="px-5 py-1.5">{p.email}</td>
							<td class="px-2 py-1.5">
								{p.principal}{#if p.name}<span class="ml-2 text-muted-ink">{p.name}</span>{/if}
							</td>
							<td class="px-2 py-1.5">{p.scope}</td>
							<td class="px-2 py-1.5 text-muted-ink">
								{#if p.bound_at}{@const when = ago(p.bound_at)}<span title={p.bound_at}>Joined {when === 'now' ? 'just now' : `${when} ago`}</span
									>{:else}Invited{/if}
							</td>
							<td class="px-5 py-1.5 text-right">
								<button
									class="rounded p-1 text-muted-ink hover:bg-accent hover:text-destructive disabled:opacity-30 disabled:hover:bg-transparent"
									disabled={p.principal === board.me}
									title={p.principal === board.me ? 'You can’t remove yourself' : 'Remove'}
									aria-label="Remove {p.email}"
									onclick={() => ((removing = p), (transferTo = ''), (confirmOpen = true))}><Trash class="size-3.5" /></button
								>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
	{#if services.length}
		<div class="border-t border-hairline">
			<h3 class="px-5 pt-3 text-[12px] font-medium text-muted-ink">Members without an invite (they act through tokens)</h3>
			<ul class="pb-1.5">
				{#each services as m (m)}
					<li class="flex items-center gap-2 px-5 py-1">
						<span>{board.nameOf(m)}</span>
						{#if board.nameOf(m) !== m}<span class="text-muted-ink">{m}</span>{/if}
						<button
							class="ml-auto rounded p-1 text-muted-ink hover:bg-accent hover:text-destructive disabled:opacity-30 disabled:hover:bg-transparent"
							disabled={m === board.me}
							title={m === board.me ? 'You can’t remove yourself' : 'Remove'}
							aria-label="Remove {m}"
							onclick={() => ((removingMember = m), (transferTo = ''), (memberConfirmOpen = true))}><Trash class="size-3.5" /></button
						>
					</li>
				{/each}
			</ul>
		</div>
	{/if}
	<footer class="border-t border-hairline px-5 py-3">
		<form class="flex flex-wrap items-center gap-2" onsubmit={invite}>
			<input bind:value={email} type="email" placeholder="email@example.com" class="h-8 w-56 rounded-md border border-hairline bg-surface px-2 focus:border-signal focus:outline-none" aria-label="Email to invite" />
			<input
				bind:value={principal}
				oninput={() => (principalEdited = true)}
				placeholder="principal"
				maxlength={64}
				title="Who they act as here: a-z 0-9 - _ ."
				class="h-8 w-36 rounded-md border border-hairline bg-surface px-2 focus:border-signal focus:outline-none"
				aria-label="Invitee's principal"
			/>
			<select bind:value={scope} class="h-8 rounded-md border border-hairline bg-surface px-2" aria-label="Invitee's scope">
				<option value="read">read</option>
				<option value="write">write</option>
				<option value="admin">admin</option>
			</select>
			<Button type="submit" variant="ghost" size="sm" disabled={!valid || busy}><Plus class="size-4" /> Invite</Button>
		</form>
	</footer>
</section>

{#snippet reassign()}
	<label class="flex items-center gap-2 text-[13px]">
		Reassign open tickets to
		<select bind:value={transferTo} class="h-8 rounded-md border border-hairline bg-surface px-2" aria-label="Reassign open tickets to">
			<option value="">Unassigned</option>
			{#each heirs as m (m)}<option value={m}>{board.nameOf(m)}</option>{/each}
		</select>
	</label>
{/snippet}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Remove {removing?.email ?? 'this person'}?"
	description="They are signed out everywhere, and the tokens they minted are revoked. Their open tickets are unassigned or reassigned, and their leases released. Their history stays."
	confirmLabel="Remove"
	onconfirm={remove}
>
	{@render reassign()}
</ConfirmDialog>

<ConfirmDialog
	bind:open={memberConfirmOpen}
	title="Remove {removingMember ?? 'this member'}?"
	description="Their tokens are revoked, their open tickets are unassigned or reassigned, and their leases released. Their history stays."
	confirmLabel="Remove"
	onconfirm={removeMember}
>
	{@render reassign()}
</ConfirmDialog>
