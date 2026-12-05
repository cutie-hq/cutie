<!--
	A secret shown once (T-166): a new agent token, or a webhook's signing
	secret. Copy it, or Done; Done before Copy asks first ("Close without
	copying"), since cutie keeps only a hash and can't show it again.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import Copy from '@lucide/svelte/icons/copy';
	import Check from '@lucide/svelte/icons/check';
	import * as kit from '$lib/components/mobile/kit';

	let {
		title,
		secret,
		meta,
		copyLabel = 'Copy token',
		doneLabel = 'Done',
		before,
		after,
		ondone
	}: {
		title: string;
		secret: string;
		meta?: string;
		copyLabel?: string;
		doneLabel?: string;
		/** Above the title: why this browser's sign-in ended, say. */
		before?: Snippet;
		/** Under the buttons. */
		after?: Snippet;
		ondone: () => void;
	} = $props();

	let copied = $state(false);
	let warn = $state(false);

	async function copy() {
		try {
			await navigator.clipboard.writeText(secret);
			copied = true;
			warn = false;
		} catch {
			// clipboard refused: the secret is selectable
		}
	}
	function done() {
		if (copied || warn) ondone();
		else warn = true;
	}
</script>

{@render before?.()}
<h2 class="text-[24px] leading-tight font-bold">{title}</h2>
<p class="mt-1.5 text-[15px] text-muted-ink">Copy it now. cutie keeps only a hash, so it can’t be shown again.</p>
<output
	class="mt-4 block rounded-[14px] border border-signal/30 bg-signal-wash p-4 font-mono text-[16px] leading-normal [overflow-wrap:anywhere] select-all"
	aria-label="The secret">{secret}</output
>
{#if meta}<p class="mt-2.5 {kit.hint}">{meta}</p>{/if}
{#if warn}
	<div role="alert" class="mt-3.5 {kit.warn}"><strong class="font-semibold">You haven’t copied it.</strong> Close now and it’s gone for good.</div>
{/if}
<div class="mt-4 flex flex-col gap-2.5">
	<button class="flex h-[52px] items-center justify-center gap-2 rounded-xl bg-signal text-[16px] font-semibold text-primary-foreground" onclick={copy}>
		{#if copied}<Check class="size-[18px]" />Copied{:else}<Copy class="size-[18px]" />{copyLabel}{/if}
	</button>
	<button class="{kit.secondary} {warn ? 'border-destructive text-destructive' : ''}" onclick={done}>{warn ? 'Close without copying' : doneLabel}</button>
</div>
{@render after?.()}
