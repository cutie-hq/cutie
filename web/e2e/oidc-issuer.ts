import { createHash, generateKeyPairSync, randomBytes, sign } from 'node:crypto';
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';

/**
 * A fake OpenID provider for the smoke suite: discovery, keys, an authorize
 * page where the "user" types their email, and a token endpoint that checks
 * the client secret and PKCE and returns an RS256 ID token. It serves on
 * `localhost` while qt serves on 127.0.0.1, so the sign-in round trip is
 * cross-site, as with a real provider.
 */

export const CLIENT_ID = 'cutie-e2e';
export const CLIENT_SECRET = randomBytes(16).toString('hex');

const b64 = (b: Buffer | string) => Buffer.from(b).toString('base64url');

type Grant = { email: string; nonce: string; challenge: string; redirect: string };

const esc = (s: string) => s.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

async function form(req: IncomingMessage): Promise<URLSearchParams> {
	let body = '';
	for await (const chunk of req) body += chunk;
	return new URLSearchParams(body);
}

/** Listen on localhost:port (both loopback families where available); resolves to the issuer URL. */
export async function startIssuer(port: number): Promise<{ url: string; close: () => Promise<void> }> {
	const url = `http://localhost:${port}`;
	const codes = new Map<string, Grant>();
	// Made here, not at import: the specs import global-setup, and so this module.
	const { privateKey, publicKey } = generateKeyPairSync('rsa', { modulusLength: 2048 });
	const jwk = { ...publicKey.export({ format: 'jwk' }), kid: 'k1', alg: 'RS256', use: 'sig' };

	const handle = async (req: IncomingMessage, res: ServerResponse) => {
		const u = new URL(req.url ?? '/', url);
		const json = (code: number, v: unknown) => {
			res.writeHead(code, { 'Content-Type': 'application/json' });
			res.end(JSON.stringify(v));
		};
		if (u.pathname === '/.well-known/openid-configuration') {
			return json(200, {
				issuer: url,
				authorization_endpoint: `${url}/auth`,
				token_endpoint: `${url}/token`,
				jwks_uri: `${url}/keys`,
				response_types_supported: ['code'],
				subject_types_supported: ['public'],
				id_token_signing_alg_values_supported: ['RS256'],
				code_challenge_methods_supported: ['S256']
			});
		}
		if (u.pathname === '/keys') return json(200, { keys: [jwk] });
		if (u.pathname === '/auth' && req.method === 'GET') {
			const q = u.searchParams;
			if (q.get('client_id') !== CLIENT_ID || q.get('code_challenge_method') !== 'S256' || !q.get('nonce')) {
				res.writeHead(400).end('bad authorization request');
				return;
			}
			const hidden = ['redirect_uri', 'state', 'nonce', 'code_challenge']
				.map((k) => `<input type="hidden" name="${k}" value="${esc(q.get(k) ?? '')}">`)
				.join('');
			res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
			res.end(
				`<!doctype html><title>Test IdP</title><form method="post" action="/auth">${hidden}` +
					`<label for="email">Email</label> <input id="email" name="email" type="email"> <button>Continue</button></form>`
			);
			return;
		}
		if (u.pathname === '/auth' && req.method === 'POST') {
			const f = await form(req);
			const code = randomBytes(12).toString('hex');
			codes.set(code, { email: f.get('email') ?? '', nonce: f.get('nonce') ?? '', challenge: f.get('code_challenge') ?? '', redirect: f.get('redirect_uri') ?? '' });
			const back = new URL(f.get('redirect_uri') ?? '');
			back.searchParams.set('code', code);
			back.searchParams.set('state', f.get('state') ?? '');
			res.writeHead(302, { Location: back.toString() }).end();
			return;
		}
		if (u.pathname === '/token' && req.method === 'POST') {
			const f = await form(req);
			let id = f.get('client_id'),
				secret = f.get('client_secret');
			const basic = req.headers.authorization?.match(/^Basic (.+)$/);
			if (basic) [id, secret] = Buffer.from(basic[1], 'base64').toString().split(':').map(decodeURIComponent);
			if (id !== CLIENT_ID || secret !== CLIENT_SECRET) return json(401, { error: 'invalid_client' });
			const g = codes.get(f.get('code') ?? '');
			codes.delete(f.get('code') ?? '');
			const challenge = b64(createHash('sha256').update(f.get('code_verifier') ?? '').digest());
			if (!g || g.challenge !== challenge || g.redirect !== f.get('redirect_uri')) return json(400, { error: 'invalid_grant' });
			const now = Math.floor(Date.now() / 1000);
			const head = b64(JSON.stringify({ alg: 'RS256', kid: 'k1', typ: 'JWT' }));
			const claims = b64(
				JSON.stringify({ iss: url, aud: CLIENT_ID, sub: 'sub-' + g.email, email: g.email, email_verified: true, nonce: g.nonce, iat: now, exp: now + 300 })
			);
			const sig = b64(sign('RSA-SHA256', Buffer.from(`${head}.${claims}`), privateKey));
			return json(200, { access_token: 'at', token_type: 'Bearer', expires_in: 300, id_token: `${head}.${claims}.${sig}` });
		}
		res.writeHead(404).end();
	};

	const servers: Server[] = [];
	for (const host of ['127.0.0.1', '::1']) {
		const s = createServer((req, res) => void handle(req, res));
		const ok = await new Promise<boolean>((resolve) => {
			s.once('error', () => resolve(false));
			s.listen(port, host, () => resolve(true));
		});
		if (ok) servers.push(s);
		else if (host === '127.0.0.1') throw new Error(`fake OIDC issuer: cannot listen on 127.0.0.1:${port}`);
	}
	return {
		url,
		close: () => Promise.all(servers.map((s) => new Promise<void>((r) => s.close(() => r())))).then(() => undefined)
	};
}
