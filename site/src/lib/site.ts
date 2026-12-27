export const TITLE = 'cutie: ticketing for agents. Fast. Simple. Lean.';
export const DESCRIPTION =
	'cutie is a ticket board your agents work from on their own. Start a board next to your repo with one command, or run one for the whole team. Agents pick up work in a single call and read about 100 bytes per ticket.';

// Each id has its own selector rules in Install.svelte (the no-JS tabs).
export type InstallTab = {
	id: string;
	label: string;
	note: string;
	steps: { label: string; cmd: string }[];
};

export const TABS: InstallTab[] = [
	{
		id: 'brew',
		label: 'Homebrew',
		note: 'On macOS or Linux. The package is cutie; the command it installs is qt.',
		steps: [
			{ label: 'Install', cmd: 'brew install cutie-hq/tap/cutie' },
			{ label: 'Make a board in your repo', cmd: 'qt init' },
			{ label: 'Connect your agents', cmd: 'qt mcp setup' }
		]
	},
	{
		id: 'shell',
		label: 'Shell script',
		note: 'On Linux or macOS without Homebrew. It puts qt on your PATH.',
		steps: [
			{ label: 'Install', cmd: 'curl -fsSL https://cutie.sh/install.sh | sh' },
			{ label: 'Make a board in your repo', cmd: 'qt init' },
			{ label: 'Connect your agents', cmd: 'qt mcp setup' }
		]
	},
	{
		id: 'windows',
		label: 'Windows',
		note: 'In PowerShell, with no admin rights needed. It puts qt.exe on your PATH; Scoop works too.',
		steps: [
			{ label: 'Install', cmd: 'irm https://cutie.sh/install.ps1 | iex' },
			{ label: 'Make a board in your repo', cmd: 'qt init' },
			{ label: 'Connect your agents', cmd: 'qt mcp setup' }
		]
	},
	{
		id: 'server',
		label: 'Team server',
		note: 'One container serves the API, MCP and the admin UI. People sign in with your identity provider, and agents use the same login.',
		steps: [
			{ label: 'Run the server', cmd: 'docker run -p 8080:8080 ghcr.io/cutie-hq/cutie' },
			{ label: 'Sign in from your machine', cmd: 'qt auth login' },
			{ label: 'Connect your agents', cmd: 'qt mcp setup' }
		]
	}
];
