<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { fn } from 'storybook/test';
	import ApproveCard from '$lib/components/ApproveCard.svelte';
	import { admin, device, reader, tokenSignIn, writer } from '../fixtures';

	const { Story } = defineMeta({ title: 'Auth/ApproveCard', component: ApproveCard });
</script>

<!-- What a page hands the card: the request's details around the Access row. -->
{#snippet details(access: import('svelte').Snippet)}
	<p class="mt-5 text-[13.5px]"><b>{device.device}</b> wants to use cutie as you through <b>{device.client}</b>.</p>
	<dl class="mt-4 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13px]">
		<dt class="text-muted-ink">From</dt>
		<dd class="font-mono text-[12.5px]">{device.ip}</dd>
		{@render access()}
	</dl>
{/snippet}

<Story name="Loading" asChild>
	<ApproveCard title="Sign in a device" me={null} scope="write" onapprove={fn()} ondeny={fn()} />
</Story>

<Story name="Error" asChild>
	<ApproveCard title="Sign in a device" me={null} error="Could not reach the server." scope="write" onapprove={fn()} ondeny={fn()} />
</Story>

<Story name="One allowed scope" asChild>
	<ApproveCard title="Sign in a device" me={reader} scope="read" request={details} onapprove={fn()} ondeny={fn()} />
</Story>

<Story name="Several scopes" asChild>
	<ApproveCard title="Sign in a device" me={admin} scope="write" request={details} onapprove={fn()} ondeny={fn()} />
</Story>

<Story name="Pending request" asChild>
	<ApproveCard title="Sign in a device" me={writer} scope="write" request={details} onapprove={fn()} ondeny={fn()} />
</Story>

<Story name="Signed in with a token" asChild>
	<ApproveCard title="Sign in a device" me={tokenSignIn} scope="write" request={details} onapprove={fn()} ondeny={fn()} />
</Story>

<Story name="Busy" asChild>
	<ApproveCard title="Sign in a device" me={writer} scope="write" busy request={details} onapprove={fn()} ondeny={fn()} />
</Story>

<Story name="Done" asChild>
	<ApproveCard
		title="Sign in a device"
		me={admin}
		scope="write"
		done={{ title: 'Device signed in', text: 'Return to your terminal: qt is signed in as you.' }}
		onapprove={fn()}
		ondeny={fn()}
	/>
</Story>
