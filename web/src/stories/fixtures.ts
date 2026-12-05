// Fixtures and msw helpers for the Storybook stories (dev-only: the app never
// imports this folder). Payloads are typed with the wire aliases, never
// hand-written shapes.
import { delay, HttpResponse } from 'msw';
import type { DeviceInfo, ErrorEnvelope, Me, OAuthRequest } from '$lib/api/types';

// Signed in with SSO: may approve (T-169). tokenSignIn is a browser signed in with a token, which may not.
export const admin: Me = { principal: 'maya', workspace: 'platform', scope: 'admin', can_mint: true };
export const writer: Me = { ...admin, scope: 'write' };
export const reader: Me = { ...admin, scope: 'read' };
export const tokenSignIn: Me = { ...writer, can_mint: false };

export const device: DeviceInfo = {
	user_code: 'WDJB-MJHT',
	device: 'maya@laptop',
	client: 'qt-cli',
	ip: '203.0.113.7',
	created_at: '2026-11-29T14:05:00Z',
	expires_at: '2026-11-29T14:20:00Z'
};

export const hostedApp: OAuthRequest = { client: 'Claude', redirect_host: 'claude.ai', access: 'write' };
export const localApp: OAuthRequest = { client: 'Claude Code', redirect_host: '127.0.0.1:53682', local: true, access: 'write' };

/** A response with the API's real error envelope. */
export const fail = (status: number, error: ErrorEnvelope['error']) => () => HttpResponse.json<ErrorEnvelope>({ error }, { status });

/** `/v1/me` signed out. */
export const signedOut = fail(401, { code: 'unauthorized', message: 'not signed in' });

/** A response that never comes: loading and busy states. */
export const pending = async () => {
	await delay('infinite');
	return new HttpResponse(null);
};

/** 204, as the approve/deny routes answer. */
export const noContent = () => new HttpResponse(null, { status: 204 });

/**
 * A story `beforeEach` that adds query params to the preview's own URL, for a
 * page that reads `window.location.search` (sign-in) rather than `$app/state`
 * (whose `page.url` the SvelteKit framework mocks). Cleanup removes them again.
 */
export function withSearch(params: Record<string, string>) {
	return () => {
		const set = (f: (u: URL) => void) => {
			const u = new URL(location.href);
			f(u);
			history.replaceState(history.state, '', u);
		};
		set((u) => Object.entries(params).forEach(([k, v]) => u.searchParams.set(k, v)));
		return () => set((u) => Object.keys(params).forEach((k) => u.searchParams.delete(k)));
	};
}

/** `parameters.sveltekit_experimental` for a page at `path` (its `$app/state` page.url). */
export const at = (path: string) => ({ state: { page: { url: new URL(path, 'http://localhost') } } });
