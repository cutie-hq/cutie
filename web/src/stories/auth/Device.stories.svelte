<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { http, HttpResponse } from 'msw';
	import { expect } from 'storybook/test';
	import Device from '../../routes/device/+page.svelte';
	import type { DeviceInfo, Me } from '$lib/api/types';
	import { admin, at, device, fail, noContent, pending, signedOut } from '../fixtures';

	/*
	 * /device reads the code from `$app/state` page.url (mocked through
	 * sveltekit_experimental) and the rest from the API (msw). The framework's
	 * goto mock never navigates, so the signed-out redirect stays on the card.
	 */
	const me = (m: Me) => http.get('/v1/me', () => HttpResponse.json<Me>(m));
	const found = http.get('/v1/auth/device/:code', () => HttpResponse.json<DeviceInfo>(device));
	const withCode = at(`/device?code=${device.user_code}`);

	const { Story } = defineMeta({ title: 'Auth/Device approval', component: Device });
</script>

<Story name="Code entry" parameters={{ sveltekit_experimental: at('/device'), msw: { handlers: [me(admin)] } }} />

<Story name="Request found" parameters={{ sveltekit_experimental: withCode, msw: { handlers: [me(admin), found] } }} />

<Story
	name="Approved"
	parameters={{ sveltekit_experimental: withCode, msw: { handlers: [me(admin), found, http.post('/v1/auth/device/:code/approve', noContent)] } }}
	play={async ({ canvas, userEvent }) => {
		await userEvent.click(await canvas.findByRole('button', { name: 'Approve' }));
		await expect(await canvas.findByRole('heading', { name: 'Device signed in' })).toBeVisible();
	}}
/>

<Story
	name="Denied"
	parameters={{ sveltekit_experimental: withCode, msw: { handlers: [me(admin), found, http.post('/v1/auth/device/:code/deny', noContent)] } }}
	play={async ({ canvas, userEvent }) => {
		await userEvent.click(await canvas.findByRole('button', { name: 'Deny' }));
		await expect(await canvas.findByRole('heading', { name: 'Sign-in denied' })).toBeVisible();
	}}
/>

<Story
	name="Unknown or expired code"
	parameters={{
		sveltekit_experimental: withCode,
		msw: { handlers: [me(admin), http.get('/v1/auth/device/:code', fail(404, { code: 'not_found', message: 'no such device code' }))] }
	}}
/>

<Story
	name="Busy"
	parameters={{ sveltekit_experimental: withCode, msw: { handlers: [me(admin), found, http.post('/v1/auth/device/:code/approve', pending)] } }}
	play={async ({ canvas, userEvent }) => {
		await userEvent.click(await canvas.findByRole('button', { name: 'Approve' }));
		await expect(canvas.getByRole('button', { name: 'Deny' })).toBeDisabled();
	}}
/>

<!-- The real page redirects to /signin?next=...; here the goto mock only records it. -->
<Story name="Not signed in" parameters={{ sveltekit_experimental: withCode, msw: { handlers: [http.get('/v1/me', signedOut)] } }} />
