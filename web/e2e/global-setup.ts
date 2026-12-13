import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, openSync, readFileSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { CLIENT_ID, CLIENT_SECRET, startIssuer } from './oidc-issuer';

/**
 * Build qt with the UI once, serve a fresh workspace from a temp dir on a
 * free port, and seed it through the API. Workers get the URL and tokens
 * from the environment. The returned function is the teardown: it stops the
 * server it started (by its handle) and removes the temp dir.
 */

const root = fileURLToPath(new URL('../..', import.meta.url));
export const qt = join(root, 'bin/qt');

/** The environment for qt on the local board: nothing pointing it at a server. */
export function localQtEnv(): NodeJS.ProcessEnv {
	const env = { ...process.env };
	for (const k of ['CUTIE_URL', 'CUTIE_TOKEN', 'CUTIE_DB', 'CUTIE_AS']) delete env[k];
	return env;
}

/** Invited to sign in through the fake identity provider (oidc-issuer.ts). */
export const ssoEmail = 'sso@example.test';
/** An admin invited the same way: minting and rotating tokens take an SSO sign-in (T-169). */
export const ssoAdminEmail = 'sso-admin@example.test';

/** The tickets the specs rely on, in creation order (SMK-1, SMK-2, ...). */
export const seed = [
	{ title: 'Board shows this seeded ticket', status: 'todo', priority: 2 },
	{ title: 'Drag me to in progress', status: 'todo', priority: 1 },
	{ title: 'Read-only cannot move me', status: 'todo', priority: 2 }
];

function run(cmd: string, args: string[]): string {
	try {
		return execFileSync(cmd, args, { cwd: root, encoding: 'utf8', stdio: 'pipe' });
	} catch (e) {
		const err = e as { stdout?: string; stderr?: string };
		console.error(err.stdout, err.stderr);
		throw e;
	}
}

function freePort(): Promise<number> {
	return new Promise((resolve, reject) => {
		const s = createServer();
		s.once('error', reject);
		s.listen(0, '127.0.0.1', () => {
			const { port } = s.address() as { port: number };
			s.close(() => resolve(port));
		});
	});
}

function stop(child: ChildProcess): Promise<void> {
	if (child.exitCode !== null || child.signalCode !== null) return Promise.resolve();
	return new Promise((resolve) => {
		const kill = setTimeout(() => child.kill('SIGKILL'), 5_000);
		child.once('exit', () => {
			clearTimeout(kill);
			resolve();
		});
		child.kill('SIGTERM');
	});
}

export default async function globalSetup() {
	// Two runs, in order: one make with both goals would build them in
	// parallel under an inherited -j, and qt could embed a half-copied UI.
	run('make', ['--no-print-directory', 'web-build']);
	run('make', ['--no-print-directory', 'build']);

	const data = mkdtempSync(join(tmpdir(), 'cutie-e2e-'));
	run(qt, ['admin', '--data', data, 'workspace', 'add', 'smoke']);
	const add = (ws: string, principal: string, scope: string) =>
		JSON.parse(run(qt, ['admin', '--data', data, 'token', 'add', ws, principal, '--scope', scope, '--json'])).token as string;
	// Tokens don't mint tokens (T-169): every token here comes from qt admin.
	const admin = add('smoke', 'e2e-admin', 'admin');
	const read = add('smoke', 'e2e-reader', 'read');
	const bot = add('smoke', 'e2e-bot', 'write');
	// A second workspace, left without projects, for first-run onboarding.
	run(qt, ['admin', '--data', data, 'workspace', 'add', 'fresh']);
	const fresh = add('fresh', 'e2e-fresh', 'admin');

	const url = `http://127.0.0.1:${await freePort()}`;
	const issuer = await startIssuer(await freePort());
	const log = join(data, 'serve.log');
	const out = openSync(log, 'a');
	const child = spawn(qt, ['serve', '--data', data, '--addr', url.slice('http://'.length), '--internal-addr', ''], {
		cwd: root,
		stdio: ['ignore', out, out],
		env: {
			...process.env,
			CUTIE_OIDC_ISSUER: issuer.url,
			CUTIE_OIDC_CLIENT_ID: CLIENT_ID,
			CUTIE_OIDC_CLIENT_SECRET: CLIENT_SECRET,
			CUTIE_OIDC_NAME: 'Test IdP',
			// Webhook specs point hooks at loopback addresses (nothing listens there).
			CUTIE_HOOKS_ALLOW_PRIVATE: '1'
		}
	});
	// A local board (qt init) and its web UI (qt ui, T-199), in their own dir.
	const localDir = mkdtempSync(join(tmpdir(), 'cutie-e2e-local-'));
	let ui: ChildProcess | undefined;
	const teardown = async () => {
		await stop(child);
		if (ui) await stop(ui);
		await issuer.close();
		rmSync(data, { recursive: true, force: true });
		// Removing the board ends its daemon (it exits when its db is gone).
		rmSync(localDir, { recursive: true, force: true });
	};

	try {
		await waitHealthy(url, child);
		const api = async (method: string, path: string, body: unknown) => {
			const res = await fetch(url + path, {
				method,
				headers: { Authorization: `Bearer ${admin}`, 'Content-Type': 'application/json' },
				body: JSON.stringify(body)
			});
			if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${await res.text()}`);
			return res.json();
		};
		await api('POST', '/v1/projects', { prefix: 'SMK', name: 'Smoke' });
		for (const t of seed) await api('POST', '/v1/tickets', t);
		await api('POST', '/v1/identities', { email: ssoEmail, principal: 'e2e-sso', scope: 'write' });
		await api('POST', '/v1/identities', { email: ssoAdminEmail, principal: 'e2e-sso-admin', scope: 'admin' });

		execFileSync('git', ['init', '-q'], { cwd: localDir });
		execFileSync(qt, ['init', '--yes'], { cwd: localDir, env: localQtEnv(), stdio: 'pipe' });
		ui = spawn(qt, ['ui', '--no-open'], { cwd: localDir, env: localQtEnv(), stdio: ['ignore', 'pipe', out] });
		process.env.CUTIE_E2E_LOCAL_URL = await printedURL(ui);
		process.env.CUTIE_E2E_LOCAL_DIR = localDir;

		process.env.CUTIE_E2E_URL = url;
		process.env.CUTIE_E2E_ADMIN = admin;
		process.env.CUTIE_E2E_READ = read;
		process.env.CUTIE_E2E_BOT = bot;
		process.env.CUTIE_E2E_FRESH = fresh;
	} catch (e) {
		await stop(child);
		if (ui) await stop(ui);
		await issuer.close();
		console.error(`qt serve log:\n` + safeRead(log));
		rmSync(data, { recursive: true, force: true });
		rmSync(localDir, { recursive: true, force: true });
		throw e;
	}
	return teardown;
}

/** The key URL qt ui prints on stdout. */
function printedURL(ui: ChildProcess): Promise<string> {
	return new Promise((resolve, reject) => {
		let seen = '';
		const timer = setTimeout(() => reject(new Error(`qt ui printed no URL within 10 s: ${seen}`)), 10_000);
		ui.stdout!.on('data', (b: Buffer) => {
			seen += b.toString();
			const m = seen.match(/http:\/\/127\.0\.0\.1:\d+\/\?key=\S+/);
			if (m) {
				clearTimeout(timer);
				resolve(m[0]);
			}
		});
		ui.once('exit', (code) => reject(new Error(`qt ui exited with ${code}: ${seen}`)));
	});
}

async function waitHealthy(url: string, child: ChildProcess) {
	const deadline = Date.now() + 10_000;
	while (Date.now() < deadline) {
		if (child.exitCode !== null) throw new Error(`qt serve exited with ${child.exitCode}`);
		try {
			if ((await fetch(url + '/healthz')).ok) return;
		} catch {
			// not listening yet
		}
		await new Promise((r) => setTimeout(r, 100));
	}
	throw new Error('qt serve did not answer /healthz within 10 s');
}

function safeRead(path: string): string {
	try {
		return readFileSync(path, 'utf8');
	} catch {
		return '(no log)';
	}
}
