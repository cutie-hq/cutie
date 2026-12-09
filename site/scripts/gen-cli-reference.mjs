// Regenerates src/content/docs/docs/reference/cli.md from `qt --help`, walking
// every command. Run it after changing the CLI:  make build && npm run gen:cli
import { execFileSync } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const here = dirname(fileURLToPath(import.meta.url));
const qt = process.env.QT ?? join(here, '../../bin/qt');
const out = join(here, '../src/content/docs/docs/reference/cli.md');
const SKIP = new Set(['help', 'completion']);
const GROUPS = ['Ticket work', 'Ticket parts', 'Workspace', 'Setup', 'Server'];

const help = (path) => execFileSync(qt, [...path, '--help'], { encoding: 'utf8', env: { ...process.env, NO_COLOR: '1' } }).replace(/\s+$/, '');

// Child commands from a help text: the top level lists them in named groups,
// every other command under "Available Commands:".
function children(text, top) {
	const names = [];
	let on = false;
	for (const line of text.split('\n')) {
		if (/^\S.*:$/.test(line)) {
			const h = line.slice(0, -1);
			on = top ? GROUPS.includes(h) : h === 'Available Commands';
			continue;
		}
		if (!on) continue;
		const m = /^ {2}(\S+)\s{2,}/.exec(line) ?? /^ {2}(\S+) /.exec(line);
		if (m && !SKIP.has(m[1])) names.push(m[1]);
	}
	return names;
}

// The help minus the global-flags block and the trailing hint.
function clean(text) {
	return text
		.replace(/\n\nGlobal Flags:\n(?: {2}.*\n?)+/, '')
		.replace(/\n\nUse "qt .*--help" for more information about a command\./, '')
		.trimEnd();
}

const globalFlags = (/Global Flags:\n((?: {2}.*\n?)+)/.exec(help(['serve'])) ?? [, ''])[1].trimEnd();

let md = `---
title: CLI reference
description: Every qt command and flag, generated from qt --help.
sidebar:
  order: 1
---

Generated from the binary's own help, so it matches the version it was built
from. Run \`qt <command> --help\` for the same text.

## Global flags

\`\`\`text
${globalFlags}
\`\`\`
`;

function walk(path, depth) {
	const text = help(path);
	md += `\n${'#'.repeat(depth)} qt ${path.join(' ')}\n\n\`\`\`text\n${clean(text)}\n\`\`\`\n`;
	for (const c of children(text, path.length === 0)) walk([...path, c], Math.min(depth + 1, 4));
}
for (const c of children(help([]), true)) walk([c], 2);
md += `
---

This page is generated. Change the text in the Go source (a command's help, or
its examples in \`cmd/qt/examples.go\`), then run \`make build && npm run gen:cli\`
in \`site/\`.
`;
writeFileSync(out, md);
console.log(`wrote ${out}`);
