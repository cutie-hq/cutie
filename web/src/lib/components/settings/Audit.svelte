<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { board } from '$lib/store.svelte';
	import { ago } from '$lib/utils';
	import type { AuditEntry } from '$lib/types';
	import { phone } from '$lib/phone.svelte';
	import Screen from '$lib/components/mobile/settings/Screen.svelte';
	import * as kit from '$lib/components/mobile/kit';

	/* Audit log (admin, T-185): who changed tokens, members, sign-ins and CI
	   trust, newest first, a page at a time. Read-only. */
	/** rev: bumped when a token is revoked or a person removed, which adds rows; other changes show on the next load. */
	let { rev = 0 }: { rev?: number } = $props();
	let rows = $state<AuditEntry[] | null>(null);
	let next = $state<number | undefined>(undefined);
	let loading = $state(false);

	async function load(more = false) {
		loading = true;
		try {
			const r = await board.backend.audit(more ? next : undefined);
			rows = more && rows ? [...rows, ...r.entries] : r.entries;
			next = r.next_cursor;
		} catch (e) {
			board.fail(e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		void rev;
		load();
	});

	const detail = (e: AuditEntry) =>
		Object.entries(e.detail ?? {})
			.map(([k, v]) => `${k}=${v}`)
			.join(' ');
	const intro = 'Who minted, rotated and revoked tokens, invited and removed people, signed in, approved devices and apps, and changed CI trust. Kept forever; ticket changes are in each ticket’s history.';
</script>

{#if phone.current}
	<Screen title="Audit log" {intro}>
		{#if rows === null}
			<p class={kit.hint}>Loading...</p>
		{:else}
			<div class={kit.rows}>
				{#each rows as e (e.seq)}
					<div class={kit.row}>
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="font-semibold">{e.action}<span class="ml-1.5 font-normal text-muted-ink">{e.target ?? ''}</span></span>
							<span class="truncate text-[14px] text-muted-ink">{e.actor ? `${e.actor} · ${e.via}` : e.via}, {ago(e.at)}{detail(e) ? ' · ' + detail(e) : ''}</span>
						</span>
					</div>
				{/each}
			</div>
			{#if next}
				<button class="mt-3 {kit.secondary}" disabled={loading} onclick={() => load(true)}>Load more</button>
			{/if}
		{/if}
	</Screen>
{:else}
	<section id="audit" class="mt-4 scroll-mt-4 rounded-lg border border-hairline bg-surface">
		<header class="border-b border-hairline px-5 py-4">
			<h2 class="text-[15px] font-semibold">Audit log</h2>
			<p class="mt-1 max-w-[62ch] text-muted-ink">{intro}</p>
		</header>
		{#if rows === null}
			<p class="px-5 py-3 text-muted-ink">Loading...</p>
		{:else if rows.length === 0}
			<p class="px-5 py-3 text-muted-ink">Nothing recorded yet.</p>
		{:else}
			<div class="overflow-x-auto">
				<table class="w-full min-w-[640px] text-left">
					<thead class="text-[12px] text-muted-ink">
						<tr class="border-b border-hairline">
							<th class="px-5 py-2 font-medium">When</th>
							<th class="px-2 py-2 font-medium">Who</th>
							<th class="px-2 py-2 font-medium">Action</th>
							<th class="px-2 py-2 font-medium">Target</th>
							<th class="px-5 py-2 font-medium">Details</th>
						</tr>
					</thead>
					<tbody>
						{#each rows as e (e.seq)}
							<tr class="border-b border-hairline/70 align-top last:border-0">
								<td class="tnum px-5 py-1.5 whitespace-nowrap text-muted-ink" title={e.at}>{ago(e.at)}</td>
								<td class="px-2 py-1.5">{e.actor ?? ''}<span class="font-mono text-[12px] text-muted-ink" class:ml-2={e.actor}>{e.via}</span></td>
								<td class="px-2 py-1.5 font-mono text-[12.5px]">{e.action}</td>
								<td class="px-2 py-1.5 font-mono text-[12.5px]">{e.target ?? ''}</td>
								<td class="px-5 py-1.5 text-[12.5px] wrap-anywhere text-muted-ink">{detail(e)}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
			{#if next}
				<div class="border-t border-hairline px-5 py-2">
					<Button size="sm" variant="ghost" disabled={loading} onclick={() => load(true)}>Load more</Button>
				</div>
			{/if}
		{/if}
	</section>
{/if}
