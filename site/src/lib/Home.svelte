<script lang="ts">
	import githubMark from './brands/github-invertocat-black.svg?raw';
	import Install from './Install.svelte';
	import Commander from './mascots/Commander.svelte';
	import Pair from './mascots/Pair.svelte';
	import Qa from './mascots/Qa.svelte';
	import Review from './mascots/Review.svelte';
	import Setup from './mascots/Setup.svelte';
	import Skill from './mascots/Skill.svelte';

	const skills = [
		{ cmd: '/cutie:skill', mascot: Skill, text: 'Everyday work: claim a ticket, do it, hand it on, and plan new work as tickets with dependencies.' },
		{ cmd: '/cutie:review-loop', mascot: Review, text: 'Review, fix, review again until the branch is clean, then file what was already broken as new tickets.' },
		{ cmd: '/cutie:qa', mascot: Qa, text: 'Runs the real app and pokes at the flows a change touches, the way a user would.' },
		{ cmd: '/cutie:pair', mascot: Pair, text: 'You steer in the live app while the agent makes the changes, then it hands the ticket on.' },
		{ cmd: '/cutie:review', mascot: Review, text: 'One read-only pass over a diff, with findings ranked by how much they matter.' },
		{ cmd: '/cutie:setup', mascot: Setup, text: "Fits the skills to your repo: your stages, your labels, your team's rules." }
	];
	const stages = ['implement', 'review', 'qa'];
	const repo = 'https://github.com/cutie-hq/cutie';
</script>

<header>
	<div class="wrap bar">
		<a href="#top" class="logo"><Skill size={30} tight /><span>cutie</span></a>
		<nav class="mono">
			<a href="#fast">fast</a><a href="#simple">simple</a><a href="#light">lean</a><a href="#skills">skills</a><a href="/docs/">docs</a><a href="#install" class="btn install-btn">Install</a>
		</nav>
		<!-- GitHub's official mark, unmodified (brands/SOURCES.md), inlined: no extra request. -->
		<a href={repo} class="gh" aria-label="cutie on GitHub">{@html githubMark}</a>
	</div>
</header>

<main>
	<section id="top" class="wrap hero">
		<h1>Ticketing for agents. Fast. Simple. Lean.</h1>
		<div class="lede">
			<p>
				cutie is a ticket board your agents work from on their own. Start a board next to your repo with one command, or
				run one for the whole team. Agents pick up work in a single call and read about 100 bytes per ticket.
			</p>
			<div class="ctas">
				<a href="#install" class="btn lime">Install cutie</a><a href="https://demo.cutie.sh/" class="btn">Try it in your browser</a><a
					href="#skills"
					class="btn">See the skills</a
				>
			</div>
		</div>
	</section>

	<section class="wrap pillars">
		<div id="fast" class="b dith2 pillar fast">
			<div class="top">
				<h2 class="mono">fast</h2>
				<div class="big lime-text">&lt;3ms</div>
				<div class="sub">server p99, any operation</div>
			</div>
			<p>
				Every write is committed to a durable event log on disk before it's acknowledged, and the board can be rebuilt
				from that log at any time. Reads come straight from memory, so your agents never wait on the tracker.
			</p>
		</div>
		<div id="simple" class="b pillar easy">
			<h2 class="mono">simple</h2>
			<div class="mono big qt">qt init</div>
			<div class="sub">a board next to your repo, or</div>
			<p>
				A hosted version when you are ready to collaborate with your team. The choice is yours. Setup is always easy:
				one binary on SQLite, with no other outside dependencies. Sign-in is OIDC, with the accounts your team already
				has.
			</p>
			<div class="rule" aria-hidden="true"></div>
		</div>
		<div id="light" class="b pillar light">
			<h2 class="mono">lean</h2>
			<div class="big">1 call</div>
			<div class="sub">to pick up work, about 100 bytes back</div>
			<pre class="mono">&gt; claim_next
{`{"ticket":{"id":"T-42","title":"Rotate signing keys","priority":1,"version":3}}`}</pre>
			<p>Finishing a ticket tells you what it unblocked. No nulls, no echoes, no polling.</p>
		</div>
	</section>

	<section id="skills" class="dith skills">
		<div class="wrap">
			<div class="b card">
				<h2>Your agents already know how to use it.</h2>
				<p class="intro">
					The board serves its own skills over MCP. Connect Claude Code or OpenCode and they're there: nothing to install,
					and they update with the server. Each one is a whole way of working, not a prompt.
				</p>

				<div class="peekbox commander">
					<div class="cmd-text">
						<code class="mono">/cutie:commander T-4 T-7</code>
						<h3>One dispatcher for the whole board.</h3>
						<p>
							Commander runs from one session and sends out the work. Each ticket gets its own worktree and a fresh agent
							for every stage, and commander moves it from one stage to the next. It keeps track of everything in flight,
							brings you only the plans that need a decision, and finishes each ticket with a merge request.
						</p>
						<p>
							Start it with <span class="mono lime-text">auto</span> and it works the ready queue on its own, deciding routine
							plans itself and escalating the rest to you.
						</p>
					</div>
					<div class="stages" role="img" aria-label="Commander's stages: implement, review, qa, then a merge request">
						{#each stages as s (s)}<span class="stage">{s}</span><span class="link hide-s"></span>{/each}<span
							class="stage lime">merge request</span
						>
					</div>
					<Commander peek />
				</div>

				<div class="grid">
					{#each skills as s (s.cmd)}
						<div class="sk peekbox">
							<s.mascot peek />
							<div><code>{s.cmd}</code><p>{s.text}</p></div>
						</div>
					{/each}
				</div>
				<p class="also">Codex and other MCP clients get the same tools; the skills load wherever the client supports them.</p>
			</div>
		</div>
	</section>

	<section id="install" class="wrap install">
		<Install />
	</section>

	<section class="dith2 oss">
		<div class="wrap">
			<div class="b oss-box">
				<p>
					<strong>Open source.</strong> One Go binary is the CLI, the server and the admin UI. Read it, host it, change it.
				</p>
				<a class="mono" href={repo}>github.com/cutie-hq/cutie →</a>
			</div>
		</div>
	</section>
</main>

<footer>
	<div class="wrap mono">
		<span>cutie</span><span>fast, simple ticketing for agents</span>
		<span class="links"><a href="/privacy/">Privacy</a><a href="/llms.txt">llms.txt</a></span>
	</div>
</footer>

<style>
	.lime {
		background: var(--lime);
	}
	.lime-text {
		color: var(--lime);
	}

	header {
		border-bottom: 3px solid #000;
	}
	.bar {
		padding-top: 14px;
		padding-bottom: 14px;
		display: flex;
		justify-content: space-between;
		align-items: center;
		gap: 16px;
		flex-wrap: wrap;
	}
	.logo {
		display: flex;
		align-items: center;
		gap: 10px;
		text-decoration: none;
		font-weight: 900;
		font-size: 26px;
	}
	nav {
		margin-left: auto;
		display: flex;
		gap: 22px;
		font-weight: 700;
		align-items: center;
		flex-wrap: wrap;
		font-size: 15px;
	}
	.install-btn {
		background: var(--lime);
		padding: 8px 14px;
	}
	.gh {
		display: flex;
		padding: 6px;
	}
	.gh :global(svg) {
		width: 26px;
		height: 26px;
	}

	.hero {
		padding-top: 64px;
		padding-bottom: 72px;
	}
	h1 {
		margin: 0;
		font-weight: 900;
		font-size: clamp(64px, 10vw, 156px);
		line-height: 0.86;
		letter-spacing: -0.05em;
	}
	.lede {
		margin-top: 40px;
		display: flex;
		flex-wrap: wrap;
		gap: 32px;
		align-items: flex-end;
		justify-content: space-between;
	}
	.lede p {
		margin: 0;
		font-size: 21px;
		line-height: 1.5;
		max-width: 30em;
		font-weight: 500;
	}
	.ctas {
		display: flex;
		gap: 16px;
		flex-wrap: wrap;
	}

	.pillars {
		padding-bottom: 88px;
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(320px, 100%), 1fr));
		gap: 28px;
	}
	.pillar {
		padding: 28px;
	}
	.easy {
		background: #fff;
		display: flex;
		flex-direction: column;
	}
	.pillar h2 {
		margin: 0;
		font-size: 15px;
		font-weight: 500;
	}
	.big {
		font-weight: 900;
		font-size: 76px;
		line-height: 1;
		letter-spacing: -0.04em;
	}
	.sub {
		font-size: 16px;
		margin-top: 6px;
	}
	.pillar p {
		margin: 14px 0 0;
		font-size: 17px;
		line-height: 1.55;
	}
	.fast {
		padding: 0;
		color: #fff;
		display: flex;
		flex-direction: column;
	}
	.fast .top {
		background: #000;
		/* The dithered strip is the card showing through below this; gaps match .light pre. */
		padding: 28px 28px 16px;
	}
	.fast p {
		margin: auto 0 0;
		background: #000;
		padding: 14px 28px 28px;
	}
	.easy .qt {
		font-weight: 700;
		font-size: 68px;
		line-height: 1.1;
	}
	.easy .sub {
		margin-top: 2px;
	}
	.easy p + p {
		margin-top: 12px;
	}
	/* A plain black bar for "simple"; margin-top: auto pins it near the bottom. */
	.easy .rule {
		margin: auto -28px 0;
		padding-top: 28px;
		background: #000;
		background-clip: content-box;
		height: 16px;
		box-sizing: content-box;
	}
	.light {
		background: var(--lime);
	}
	.light pre {
		margin: 16px 0 0;
		background: #000;
		color: var(--lime);
		border: 3px solid #000;
		padding: 14px 16px;
		font-size: 14px;
		line-height: 1.7;
		white-space: pre-wrap;
		word-break: break-word;
	}

	.skills {
		border-top: 3px solid #000;
		border-bottom: 3px solid #000;
	}
	.skills > .wrap {
		padding-top: 80px;
		padding-bottom: 80px;
	}
	.card {
		background: #fff;
		padding: 40px;
	}
	.card h2 {
		margin: 0;
		font-weight: 900;
		font-size: clamp(40px, 5vw, 64px);
		line-height: 0.95;
		letter-spacing: -0.035em;
		max-width: 13em;
	}
	.intro {
		margin: 20px 0 0;
		font-size: 19px;
		line-height: 1.55;
		max-width: 38em;
		font-weight: 500;
	}
	.commander {
		margin-top: 36px;
		background: #000;
		color: #fff;
		border: 3px solid #000;
		padding: 28px 28px 88px;
		display: flex;
		flex-wrap: wrap;
		gap: 28px;
		align-items: center;
		justify-content: space-between;
	}
	.commander :global(.peek) {
		right: 36px;
	}
	.cmd-text {
		flex: 1 1 420px;
		min-width: 0;
	}
	.cmd-text code {
		font-size: 19px;
		font-weight: 700;
		color: var(--lime);
	}
	.cmd-text h3 {
		margin: 14px 0 0;
		font-size: 28px;
		font-weight: 900;
		line-height: 1.1;
	}
	.cmd-text p {
		margin: 12px 0 0;
		font-size: 18px;
		line-height: 1.55;
		max-width: 32em;
	}
	.stages {
		flex: 1 1 460px;
		min-width: 0;
		display: flex;
		align-items: center;
		flex-wrap: wrap;
	}
	.stage {
		border: 3px solid #000;
		background: #fff;
		color: #000;
		padding: 8px 14px;
		font: 700 15px 'Chivo Mono', monospace;
		white-space: nowrap;
	}
	.stage.lime {
		background: var(--lime);
	}
	.link {
		width: 22px;
		height: 3px;
		background: #fff;
	}
	.grid {
		margin-top: 24px;
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(300px, 100%), 1fr));
		gap: 20px;
	}
	.sk {
		border: 3px solid #000;
		background: #fff;
		padding: 18px 20px 76px;
	}
	.sk code {
		font: 700 15px 'Chivo Mono', monospace;
		background: var(--lime);
		padding: 2px 6px;
		border: 2px solid #000;
	}
	.sk p {
		margin: 12px 0 0;
		font-size: 16px;
		line-height: 1.55;
	}
	.also {
		margin: 20px 0 0;
		font-size: 15px;
		line-height: 1.55;
	}

	.install {
		padding-top: 88px;
		padding-bottom: 88px;
	}

	.oss {
		border-top: 3px solid #000;
	}
	.oss > .wrap {
		padding-top: 56px;
		padding-bottom: 56px;
	}
	.oss-box {
		background: #fff;
		padding: 28px 32px;
		display: flex;
		flex-wrap: wrap;
		gap: 20px;
		align-items: center;
		justify-content: space-between;
	}
	.oss-box p {
		margin: 0;
		font-size: 19px;
		line-height: 1.55;
		max-width: 40em;
	}
	.oss-box strong {
		font-weight: 900;
	}
	.oss-box a {
		font-weight: 700;
		font-size: 16px;
	}

	footer {
		border-top: 3px solid #000;
	}
	footer .links {
		display: flex;
		gap: 16px;
		font-size: 13px;
	}
	footer .wrap {
		padding-top: 20px;
		padding-bottom: 20px;
		display: flex;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 12px;
		font-size: 14px;
	}

	/* Below ~665px logo, nav and GitHub mark no longer fit one row: the nav takes its own row
	   and the mark stays top right. */
	@media (max-width: 680px) {
		.gh {
			order: 2;
		}
		nav {
			order: 3;
			flex-basis: 100%;
		}
	}

	/* Phone widths: the design's sizes overflow a 360px screen. */
	@media (max-width: 640px) {
		.hero {
			padding-top: 40px;
			padding-bottom: 48px;
		}
		h1 {
			font-size: clamp(44px, 13vw, 64px);
		}
		.lede p {
			font-size: 18px;
		}
		.pillars {
			padding-bottom: 56px;
		}
		/* Not .pillar: .fast keeps padding 0, its black panels go edge to edge. */
		.easy,
		.light {
			padding: 22px;
		}
		.fast .top {
			padding: 22px 22px 16px;
			/* Stacked cards have no spare height for the strip to fill. */
			margin-bottom: 20px;
		}
		.fast p {
			padding: 14px 22px 22px;
		}
		.big {
			font-size: 60px;
		}
		.easy .qt {
			font-size: 52px;
		}
		.easy .rule {
			margin-inline: -22px;
		}
		.skills > .wrap {
			padding-top: 48px;
			padding-bottom: 48px;
		}
		.card {
			padding: 22px;
		}
		.commander {
			padding: 20px 20px 104px;
		}
		/* Smaller commander so it clears the stage chips; outline stays one art pixel. */
		.commander :global(.peek) {
			width: 80px;
			height: 80px;
			--o: 5px !important; /* Bot sets --o inline from its size */
			right: 20px;
		}
		.stages {
			gap: 8px;
		}
		.install {
			padding-top: 56px;
			padding-bottom: 56px;
		}
		.oss-box {
			padding: 22px;
		}
	}
</style>
