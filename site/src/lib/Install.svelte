<!--
  Install methods as tabs that need no JavaScript: hidden radio inputs come
  first, and sibling selectors light the matching label and show its panel.
  The inputs stay focusable, so Tab reaches the group and arrow keys switch.
-->
<script lang="ts">
	import { TABS } from './site';
</script>

<div class="install" role="radiogroup" aria-label="Install method">
	{#each TABS as t, i (t.id)}
		<input class="sr" type="radio" name="install" id="install-{t.id}" checked={i === 0} />
	{/each}
	<div class="head">
		<h2>Install cutie.</h2>
		<div class="tabs">
			{#each TABS as t (t.id)}
				<label class="tab" for="install-{t.id}">{t.label}</label>
			{/each}
		</div>
	</div>
	{#each TABS as t (t.id)}
		<div class="panel" data-tab={t.id}>
			<p class="note">{t.note}</p>
			<ol>
				{#each t.steps as s, n (n)}
					<li class="b">
						<div class="step"><span class="n">{n + 1}</span><span class="label">{s.label}</span></div>
						<pre class="mono">{s.cmd}</pre>
					</li>
				{/each}
			</ol>
		</div>
	{/each}
</div>

<style>
	.head {
		display: flex;
		flex-wrap: wrap;
		gap: 24px;
		align-items: flex-end;
		justify-content: space-between;
	}
	h2 {
		margin: 0;
		font-weight: 900;
		font-size: clamp(48px, 6vw, 88px);
		line-height: 0.9;
		letter-spacing: -0.04em;
	}
	.tabs {
		display: flex;
		gap: 14px;
		flex-wrap: wrap;
	}
	.tab {
		display: inline-flex;
		align-items: center;
		box-sizing: border-box;
		border: 3px solid #000;
		box-shadow: 4px 4px 0 #000;
		font: 700 16px 'Chivo Mono', monospace;
		padding: 10px 18px;
		cursor: pointer;
		color: #000;
		background: #fff;
		min-height: 44px;
	}
	.tab:active {
		transform: translate(4px, 4px);
		box-shadow: none;
	}
	.panel {
		display: none;
	}
	/* One rule per tab: the checked input lights its label and shows its panel. */
	#install-brew:checked ~ .head [for='install-brew'],
	#install-shell:checked ~ .head [for='install-shell'],
	#install-windows:checked ~ .head [for='install-windows'],
	#install-server:checked ~ .head [for='install-server'] {
		background: var(--lime);
	}
	#install-brew:focus-visible ~ .head [for='install-brew'],
	#install-shell:focus-visible ~ .head [for='install-shell'],
	#install-windows:focus-visible ~ .head [for='install-windows'],
	#install-server:focus-visible ~ .head [for='install-server'] {
		outline: 3px dashed #000;
		outline-offset: 4px;
	}
	#install-brew:checked ~ [data-tab='brew'],
	#install-shell:checked ~ [data-tab='shell'],
	#install-windows:checked ~ [data-tab='windows'],
	#install-server:checked ~ [data-tab='server'] {
		display: block;
	}
	.note {
		margin: 24px 0 0;
		font-size: 18px;
		line-height: 1.55;
		max-width: 40em;
	}
	ol {
		list-style: none;
		margin: 28px 0 0;
		padding: 0;
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(300px, 100%), 1fr));
		gap: 28px;
	}
	li {
		background: #fff;
		padding: 24px;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	.step {
		display: flex;
		gap: 14px;
		align-items: baseline;
	}
	.n {
		font-weight: 900;
		font-size: 44px;
		line-height: 1;
	}
	.label {
		font-weight: 700;
		font-size: 19px;
	}
	pre {
		margin: auto 0 0;
		background: #000;
		color: #fff;
		padding: 14px 16px;
		font-size: 16px;
		line-height: 1.6;
		white-space: pre-wrap;
		word-break: break-word;
	}
</style>
