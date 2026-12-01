<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { http, HttpResponse } from 'msw';
	import { expect, within } from 'storybook/test';
	import SignIn from '../../routes/signin/+page.svelte';
	import type { AuthMethods } from '$lib/api/types';
	import { pending, withSearch } from '../fixtures';

	const methods = (m: AuthMethods) => http.get('/v1/auth/methods', () => HttpResponse.json<AuthMethods>(m));
	const tokenOnly = methods({});
	const sso = methods({ oidc: true, oidc_name: 'Acme SSO' });
	const named = (oidc_name: string) => ({ msw: { handlers: [methods({ oidc: true, oidc_name })] } });

	/** The link a provider's sign-in button renders, found by its accessible name. */
	const shows =
		(name: string) =>
		async ({ canvasElement }: { canvasElement: HTMLElement }) => {
			await expect(await within(canvasElement).findByRole('link', { name })).toBeVisible();
		};

	const { Story } = defineMeta({ title: 'Auth/Sign in', component: SignIn });
</script>

<Story name="Token only" parameters={{ msw: { handlers: [tokenOnly] } }} />

<!-- An oidc_name we don't recognise: the generic button. -->
<Story name="SSO, generic (unknown name)" parameters={{ msw: { handlers: [sso] } }} play={shows('Sign in with Acme SSO')} />

<!-- Recognised providers (lib/auth/providers.ts); flip the theme toolbar for dark. -->
<Story name="SSO, GitLab" parameters={named('GitLab')} play={shows('Sign in with GitLab')} />

<Story name="SSO, Google" parameters={named('Google')} play={shows('Sign in with Google')} />

<Story name="SSO, Microsoft" parameters={named('Entra ID')} play={shows('Sign in with Microsoft')} />

<Story name="SSO, Okta" parameters={named('Okta')} play={shows('Sign in with Okta')} />

<Story name="SSO, Auth0" parameters={named('Auth0')} play={shows('Sign in with Auth0')} />

<Story name="SSO, Keycloak" parameters={named('Keycloak')} play={shows('Sign in with Keycloak')} />

<Story name="SSO, authentik" parameters={named('authentik')} play={shows('Sign in with authentik')} />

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
		await userEvent.type(await canvas.findByLabelText('API token'), 'cutie_example');
		await userEvent.click(canvas.getByRole('button', { name: 'Sign in' }));
		await expect(await canvas.findByRole('button', { name: 'Signing in...' })).toBeDisabled();
	}}
/>

<Story name="Methods loading" parameters={{ msw: { handlers: [http.get('/v1/auth/methods', pending)] } }} />
