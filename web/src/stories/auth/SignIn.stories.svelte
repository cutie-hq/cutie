<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { http, HttpResponse } from 'msw';
	import { expect } from 'storybook/test';
	import SignIn from '../../routes/signin/+page.svelte';
	import type { AuthMethods } from '$lib/api/types';
	import { pending, withSearch } from '../fixtures';

	const methods = (m: AuthMethods) => http.get('/v1/auth/methods', () => HttpResponse.json<AuthMethods>(m));
	const tokenOnly = methods({});
	const sso = methods({ oidc: true, oidc_name: 'Acme SSO' });

	const { Story } = defineMeta({ title: 'Auth/Sign in', component: SignIn });
</script>

<Story name="Token only" parameters={{ msw: { handlers: [tokenOnly] } }} />

<Story name="SSO" parameters={{ msw: { handlers: [sso] } }} />

<Story
	name="SSO, token expanded"
	parameters={{ msw: { handlers: [sso] } }}
	play={async ({ canvas, userEvent }) => {
		await userEvent.click(await canvas.findByRole('button', { name: 'Use an API token instead' }));
		await expect(canvas.getByLabelText('API token')).toBeVisible();
	}}
/>

<!-- The identity provider came back with no session: ?error= on the return. -->
<Story name="Not invited" parameters={{ msw: { handlers: [sso] } }} beforeEach={withSearch({ error: 'not_invited' })} />

<Story name="Return failed" parameters={{ msw: { handlers: [sso] } }} beforeEach={withSearch({ error: 'failed' })} />

<Story
	name="Busy"
	parameters={{ msw: { handlers: [tokenOnly, http.post('/v1/session', pending)] } }}
	play={async ({ canvas, userEvent }) => {
		await userEvent.type(await canvas.findByLabelText('API token'), 'qt_example');
		await userEvent.click(canvas.getByRole('button', { name: 'Sign in' }));
		await expect(await canvas.findByRole('button', { name: 'Signing in...' })).toBeDisabled();
	}}
/>

<Story name="Methods loading" parameters={{ msw: { handlers: [http.get('/v1/auth/methods', pending)] } }} />
