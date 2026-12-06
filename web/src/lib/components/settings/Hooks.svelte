<!--
	Webhooks (admin, T-166): the API's /v1/hooks as a settings section. Each
	hook sends the board's changes as they happen, in order, signed with its
	own secret. A paused (failing) hook keeps its place: resume sends what it
	missed, skip starts from now.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import type { Hook, HookFilter } from '$lib/types';
	import { ago } from '$lib/utils';
	import { Button } from '$lib/components/ui/button';
	import Panel from './Panel.svelte';
	import HookForm from './HookForm.svelte';
	import SecretReveal from './SecretReveal.svelte';
	import { describe, host, STATE } from './hooks';
	import * as kit from '$lib/components/mobile/kit';
	import Plus from '@lucide/svelte/icons/plus';
	import { toast } from 'svelte-sonner';
	import { phone } from '$lib/phone.svelte';
	import Screen from '$lib/components/mobile/settings/Screen.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';

	let rows = $state<Hook[] | null>(null);
	let sel = $state<Hook | null>(null);
	let step = $state<'detail' | 'add' | 'edit' | 'rotate' | 'delete' | null>(null);
	/** A signing secret on screen, shown once, and what it is for. */
	let secret = $state<{ value: string; meta: string } | null>(null);
	let busy = $state(false);

	async function load() {
		try {
			rows = await board.backend.hooks();
			if (sel) sel = rows.find((h) => h.id === sel!.id) ?? null;
		} catch (e) {
			board.fail(e);
		}
	}
	$effect(() => {
		load();
	});

	/** Run an API call and what follows it, then reload; false (and why, in a toast) when it failed. */
	async function act(fn: () => Promise<void>): Promise<boolean> {
		if (busy) return false;
		busy = true;
		try {
			await fn();
			await load();
			return true;
		} catch (e) {
			board.fail(e);
			return false;
		} finally {
			busy = false;
		}
	}

	function open(h: Hook) {
		sel = h;
		step = 'detail';
	}
	function close() {
		step = null;
		sel = null;
	}

	const add = (v: { url?: string; filter: HookFilter }) =>
		act(async () => {
			const h = await board.backend.createHook({ url: v.url!, filter: v.filter });
			step = null;
			secret = { value: h.secret, meta: `For ${host(h)}. Sending starts with the next event.` };
		});
	function edit(v: { url?: string; filter: HookFilter }) {
		const h = sel;
		if (!h) return;
		act(async () => {
			await board.backend.patchHook(h.id, { ...(v.url ? { url: v.url } : {}), filter: v.filter });
			toast('Webhook saved');
			step = 'detail';
		});
	}
	function resume() {
		const h = sel;
		if (h) act(async () => void (await board.backend.patchHook(h.id, { enabled: true }), toast(`Resumed ${host(h)}`)));
	}
	function skip() {
		const h = sel;
		if (!h) return;
		act(async () => {
			const r = await board.backend.resetHook(h.id);
			toast(`Skipped ${(r.cursor - r.from).toLocaleString()} events. ${host(h)} sends from now.`);
		});
	}
	function toggle() {
		const h = sel;
		if (h) act(async () => void (await board.backend.patchHook(h.id, { enabled: h.state === 'disabled' })));
	}
	function rotate() {
		const h = sel;
		if (!h) return;
		act(async () => {
			const v = await board.backend.rotateHookSecret(h.id);
			secret = { value: v, meta: `For ${host(h)}. The old secret stopped verifying just now.` };
			close();
		});
	}
	function remove() {
		const h = sel;
		if (!h) return;
		act(async () => {
			await board.backend.deleteHook(h.id);
			toast(`Deleted the webhook to ${host(h)}`);
			close();
		});
	}

	const when = (iso: string | undefined) => {
		if (!iso) return '';
		const a = ago(iso);
		return a === 'now' ? 'just now' : `${a} ago`;
	};
	const sub = (h: Hook) => describe(h.filter) + (h.lag ? `; ${h.lag.toLocaleString()} waiting` : '');
</script>

{#snippet tag(h: Hook)}
	<span class="inline-flex shrink-0 items-center gap-1.5 rounded-md bg-muted px-2 py-0.5 text-[13px]">
		<span class="size-2 rounded-full" style:background={STATE[h.state].dot}></span>{STATE[h.state].label}
	</span>
{/snippet}

{#if phone.current}
	<Screen title="Webhooks" intro="Each one gets the board’s changes as they happen, in order, signed with its own secret.">
		{#snippet action()}<button class={kit.action} onclick={() => (step = 'add')}>Add</button>{/snippet}
		{#if rows === null}
			<p class={kit.hint}>Loading...</p>
		{:else if !rows.length}
			<p class={kit.hint}>No webhooks yet. Add one to send the board’s changes to another system.</p>
		{:else}
			<div class={kit.rows}>
				{#each rows as h (h.id)}
					<button class={kit.row} onclick={() => open(h)} aria-label="Webhook {host(h)}, {STATE[h.state].label}">
						<span class="h-[26px] w-1 shrink-0 rounded-full" style:background={STATE[h.state].dot}></span>
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="truncate font-semibold">{host(h)}</span>
							<span class="truncate text-[14px] text-muted-ink">{sub(h)}</span>
						</span>
						{@render tag(h)}
						<ChevronRight class="size-4 shrink-0 text-muted-ink" />
					</button>
				{/each}
			</div>
			<p class="mt-3 {kit.hint}">A paused webhook keeps its place. Resume sends what it missed; skip starts from now.</p>
		{/if}
	</Screen>
{:else}
	<section id="hooks" class="mt-4 scroll-mt-4 rounded-lg border border-hairline bg-surface">
		<header class="flex flex-wrap items-start gap-3 border-b border-hairline px-5 py-4">
			<div class="min-w-0 flex-1">
				<h2 class="text-[15px] font-semibold">Webhooks</h2>
				<p class="mt-1 max-w-[62ch] text-muted-ink">
					Each one gets the board’s changes as they happen, in order, signed with its own secret. A paused webhook keeps its
					place: resume sends what it missed; skip starts from now.
				</p>
			</div>
			<Button variant="ghost" size="sm" onclick={() => (step = 'add')}><Plus class="size-4" /> Add webhook</Button>
		</header>
		{#if rows === null}
			<p class="px-5 py-3 text-muted-ink">Loading...</p>
		{:else if !rows.length}
			<p class="px-5 py-3 text-muted-ink">No webhooks yet. Add one to send the board’s changes to another system.</p>
		{:else}
			<ul>
				{#each rows as h (h.id)}
					<li class="border-b border-hairline/70 last:border-0">
						<button class="flex w-full items-center gap-3 px-5 py-2 text-left hover:bg-accent/60" onclick={() => open(h)} aria-label="Webhook {host(h)}, {STATE[h.state].label}">
							<span class="min-w-0 flex-1">
								<span class="block font-medium">{host(h)}</span>
								<span class="block truncate text-[12.5px] text-muted-ink">{sub(h)}</span>
							</span>
							{@render tag(h)}
						</button>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/if}

<Panel open={step !== null} label={step === 'add' ? 'Add a webhook' : sel ? host(sel) : 'Webhook'} onclose={close}>
	{#if step === 'add'}
		<h2 class="mb-4 text-[22px] leading-tight font-bold">Add a webhook</h2>
		<HookForm {busy} onsubmit={add} />
	{:else if sel && step === 'edit'}
		<h2 class="mb-4 text-[22px] leading-tight font-bold">Edit {host(sel)}</h2>
		<HookForm hook={sel} {busy} onsubmit={edit} />
	{:else if sel && step === 'rotate'}
		<h2 class="text-[22px] leading-tight font-bold">New signing secret for {host(sel)}?</h2>
		<p class="mt-3 {kit.warn}">The current secret stops verifying at once: update the receiver with the new one right after.</p>
		<div class="mt-4 flex flex-col gap-2.5">
			<button class={kit.primary} disabled={busy} onclick={rotate}>Make a new secret</button>
			<button class={kit.secondary} onclick={() => (step = 'detail')}>Back</button>
		</div>
	{:else if sel && step === 'delete'}
		<h2 class="text-[22px] leading-tight font-bold">Delete the webhook to {host(sel)}?</h2>
		<p class="mt-3 {kit.warn}">It stops sending now{sel.lag ? `, and the ${sel.lag.toLocaleString()} waiting events are dropped` : ''}. This can’t be undone.</p>
		<div class="mt-4 flex flex-col gap-2.5">
			<button class={kit.danger} disabled={busy} onclick={remove}>Delete webhook</button>
			<button class={kit.secondary} onclick={() => (step = 'detail')}>Back</button>
		</div>
	{:else if sel}
		<div class="flex items-center gap-2 md:pr-8">
			<h2 class="min-w-0 flex-1 truncate text-[22px] leading-tight font-bold">{host(sel)}</h2>
			{@render tag(sel)}
		</div>
		{#if sel.state === 'failing'}
			<div role="alert" class="mt-3 {kit.warn}">
				<strong class="font-semibold">Paused {when(sel.failing_since)}.</strong>
				{sel.last_error ? `The receiver answered: ${sel.last_error}.` : 'Delivery kept failing.'}
				{sel.lag ? `${sel.lag.toLocaleString()} events are waiting.` : ''}
			</div>
		{:else if sel.last_error}
			<p class="mt-3 {kit.hint}">Retrying since {when(sel.retrying_since)}: {sel.last_error}</p>
		{/if}
		<dl class="mt-3.5 {kit.dl}">
			<dt class="text-muted-ink">Sends</dt><dd>{describe(sel.filter)}</dd>
			<dt class="text-muted-ink">Sent up to</dt><dd>event {sel.cursor.toLocaleString()}{sel.lag ? `, ${sel.lag.toLocaleString()} behind` : ''}</dd>
			<dt class="text-muted-ink">Added</dt><dd>by {sel.created_by}, {new Date(sel.created_at).toLocaleDateString()}</dd>
		</dl>
		<div class="mt-4 flex flex-col gap-2.5">
			{#if sel.state === 'failing'}
				<button class={kit.primary} disabled={busy} onclick={resume}>
					{sel.lag ? `Resume and send the ${sel.lag.toLocaleString()}` : 'Resume'}
				</button>
				<button class={kit.secondary} disabled={busy} onclick={skip}>Skip them and start from now</button>
				<p class="-mt-0.5 {kit.hint}">Skipped events are never sent. Resume if the receiver needs every change.</p>
			{:else}
				<button class={kit.secondary} disabled={busy} onclick={toggle}>{sel.state === 'disabled' ? 'Turn on' : 'Turn off'}</button>
			{/if}
			<div class="grid grid-cols-3 gap-2">
				<button class="{kit.secondary} h-12 text-[15px]" onclick={() => (step = 'edit')}>Edit</button>
				<button class="{kit.secondary} h-12 text-[15px]" onclick={() => (step = 'rotate')}>New secret</button>
				<button class="{kit.secondary} h-12 text-[15px] text-destructive" onclick={() => (step = 'delete')}>Delete</button>
			</div>
		</div>
	{/if}
</Panel>

<Panel open={secret !== null} label="Signing secret" dismissable={false} onclose={() => (secret = null)}>
	{#if secret}
		<SecretReveal title="Signing secret" secret={secret.value} meta={secret.meta} copyLabel="Copy secret" ondone={() => (secret = null)}>
			{#snippet after()}
				<p class="mt-3 {kit.hint}">
					Your receiver checks each request’s <code class="font-mono text-[13px]">X-Cutie-Signature</code> with it.
				</p>
			{/snippet}
		</SecretReveal>
	{/if}
</Panel>
