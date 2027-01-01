// Regenerates public/og.png, the 1200×630 link-preview card (og:image and
// twitter:image, T-269), in the home page's one-bit look. Satori lays it out
// and draws the text as outlines with the site's own fonts; resvg renders that
// SVG to PNG. Run it after changing the card or the headline, and commit the
// PNG:  npm run gen:og
import satori from 'satori';
import { Resvg } from '@resvg/resvg-js';
import { readFileSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const out = new URL('../public/og.png', import.meta.url);

// Satori reads .woff, not .woff2: the @fontsource packages ship both.
const font = (pkg, file) => readFileSync(require.resolve(`${pkg}/files/${file}`));
const fonts = [
	{ name: 'Chivo', weight: 900, style: 'normal', data: font('@fontsource/chivo', 'chivo-latin-900-normal.woff') },
	{ name: 'Chivo Mono', weight: 700, style: 'normal', data: font('@fontsource/chivo-mono', 'chivo-mono-latin-700-normal.woff') }
];

const W = 1200;
const H = 630;
const PAD = 60;
const LIME = '#c6f432'; // --lime in styles/brand.css

// The header logo: the 12×12 one-bit robot of lib/mascots/Bot.svelte.
const bot =
	'data:image/svg+xml;utf8,' +
	encodeURIComponent(
		'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12" shape-rendering="crispEdges"><rect x="5" y="0" width="2" height="2"/><rect x="1" y="2" width="10" height="7"/><rect x="2" y="3" width="8" height="5" fill="#fff"/><rect x="3" y="4" width="2" height="2"/><rect x="7" y="4" width="2" height="2"/><rect x="5" y="6" width="2" height="1"/><rect x="3" y="9" width="6" height="3"/></svg>'
	);

// A Satori element: every box is a flexbox.
const h = (type, style, ...children) => ({ type, props: { style: { display: 'flex', ...style }, children } });

// One of the home page's three pillars, as a card: a mono label over its figure.
const pillar = (label, figure, { bg = '#fff', fg = '#000', labelColor = fg, mono = false } = {}) =>
	h(
		'div',
		{
			flexDirection: 'column',
			background: bg,
			color: fg,
			border: '5px solid #000',
			boxShadow: '8px 8px 0 #000',
			padding: '10px 26px 14px',
			marginRight: 36
		},
		h('div', { fontFamily: 'Chivo Mono', fontWeight: 700, fontSize: 22, color: labelColor }, label),
		h(
			'div',
			{
				fontFamily: mono ? 'Chivo Mono' : 'Chivo',
				fontWeight: mono ? 700 : 900,
				fontSize: 52,
				lineHeight: 1,
				letterSpacing: mono ? 0 : '-0.03em'
			},
			figure
		)
	);

const card = h(
	'div',
	{ width: W, height: H, flexDirection: 'column', background: '#fff', color: '#000', fontFamily: 'Chivo' },
	// The header: logo and wordmark, the address, and a rule.
	h(
		'div',
		{ height: 104, padding: `0 ${PAD}px`, alignItems: 'center', justifyContent: 'space-between', borderBottom: '5px solid #000' },
		h(
			'div',
			{ alignItems: 'center' },
			{ type: 'img', props: { src: bot, width: 56, height: 56, style: { marginRight: 18 } } },
			h('div', { fontWeight: 900, fontSize: 54, letterSpacing: '-0.02em' }, 'cutie')
		),
		h('div', { fontFamily: 'Chivo Mono', fontWeight: 700, fontSize: 30 }, 'cutie.sh')
	),
	// The hero headline, set as on the home page.
	h(
		'div',
		{
			flexGrow: 1,
			flexDirection: 'column',
			justifyContent: 'center',
			padding: `0 ${PAD}px`,
			fontWeight: 900,
			fontSize: 116,
			lineHeight: 0.86,
			letterSpacing: '-0.05em',
			whiteSpace: 'nowrap'
		},
		h('div', {}, 'Ticketing for agents.'),
		h('div', {}, 'Fast. Simple. Lean.')
	),
	// A .dith2 band (white dots on black, 5px apart) under the pillars.
	h(
		'div',
		{
			height: 150,
			padding: `0 ${PAD}px`,
			alignItems: 'center',
			backgroundColor: '#000',
			backgroundImage: 'radial-gradient(circle, #fff 1px, transparent 1.2px)',
			backgroundSize: '5px 5px'
		},
		pillar('fast', '<3ms', { bg: '#000', fg: LIME, labelColor: '#fff' }),
		pillar('simple', 'qt init', { mono: true }),
		pillar('lean', '1 call', { bg: LIME })
	)
);

const svg = await satori(card, { width: W, height: H, fonts });
const png = new Resvg(svg, { fitTo: { mode: 'width', value: W } }).render().asPng();
writeFileSync(out, png);
console.log(`public/og.png: ${W}×${H}, ${png.length} bytes`);
