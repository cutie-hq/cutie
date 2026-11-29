<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { http, HttpResponse } from 'msw';
	import { expect } from 'storybook/test';
	import Authorize from '../../routes/oauth/authorize/+page.svelte';
	import type { Me, OAuthRedirect, OAuthRequest } from '$lib/api/types';
	import { admin, at, fail, hostedApp, localApp, writer } from '../fixtures';

	const me = (m: Me) => http.get('/v1/me', () => HttpResponse.json<Me>(m));
	const request = (r: OAuthRequest) => http.get('/v1/oauth/authorize', () => HttpResponse.json<OAuthRequest>(r));
	const query = at('/oauth/authorize?response_type=code&client_id=c_123&redirect_uri=https%3A%2F%2Fclaude.ai%2Fcallback&state=xyz');

	const { Story } = defineMeta({ title: 'Auth/OAuth authorize', component: Authorize });
</script>

<Story name="Hosted request" parameters={{ sveltekit_experimental: query, msw: { handlers: [me(writer), request(hostedApp)] } }} />

<Story name="Local request" parameters={{ sveltekit_experimental: query, msw: { handlers: [me(writer), request(localApp)] } }} />

<Story name="Scope picker" parameters={{ sveltekit_experimental: query, msw: { handlers: [me(admin), request(hostedApp)] } }} />

<!--
	After approving, the page sets its outcome and then location.assign()s
	the app's redirect. A hash-only redirect keeps the preview on this story.
-->
<Story
	name="Done"
	parameters={{
		sveltekit_experimental: query,
		msw: {
			handlers: [me(admin), request(hostedApp), http.post('/v1/oauth/authorize', () => HttpResponse.json<OAuthRedirect>({ redirect: '#approved' }))]
		}
	}}
	play={async ({ canvas, userEvent }) => {
		await userEvent.click(await canvas.findByRole('button', { name: 'Approve' }));
		await expect(await canvas.findByRole('heading', { name: 'Claude connected' })).toBeVisible();
	}}
/>

<Story
	name="Error"
	parameters={{
		sveltekit_experimental: query,
		msw: {
			handlers: [
				me(admin),
				http.get(
					'/v1/oauth/authorize',
					fail(400, {
						code: 'invalid',
						message: 'PKCE is required: code_challenge (S256, base64url) and code_challenge_method=S256',
						extra: { redirect: 'https://claude.ai/callback?error=invalid_request&state=xyz' }
					})
				)
			]
		}
	}}
/>
