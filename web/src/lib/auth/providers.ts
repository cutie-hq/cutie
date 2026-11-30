/**
 * Identity providers the sign-in page recognises by `oidc_name`, for a
 * branded button. Purely cosmetic: qt's OIDC works with any issuer, and an
 * unrecognised name gets the generic button. Every asset is the provider's
 * official file, unmodified (brands/SOURCES.md), loaded as an image.
 */
import googleLight from './brands/google-light.svg';
import googleDark from './brands/google-dark.svg';
import microsoftLight from './brands/microsoft-light.svg';
import microsoftDark from './brands/microsoft-dark.svg';
import gitlab from './brands/gitlab.svg';
import oktaBlack from './brands/okta-black.png';
import oktaWhite from './brands/okta-white.png';
import auth0Black from './brands/auth0-black.png';
import auth0White from './brands/auth0-white.png';
import keycloak from './brands/keycloak.svg';
import authentikColor from './brands/authentik-color.svg';
import authentikWhite from './brands/authentik-white.svg';

/**
 * `button`: the brand's own pre-made button, shown as is (`alt` is its text).
 * `lockup`: a logo with its wordmark, standing in for the name after "Sign in with".
 * `logo`: a mark beside "Sign in with <name>".
 * `dark` is the variant for the dark theme, when the brand has one. `size`
 * (classes) overrides the image's size: some official files carry wide
 * clear space, so they render larger, with negative margins absorbing it.
 */
export type Provider =
	| { kind: 'button'; light: string; dark: string; alt: string }
	| { kind: 'lockup' | 'logo'; light: string; dark?: string; size?: string };

const google: Provider = { kind: 'button', light: googleLight, dark: googleDark, alt: 'Sign in with Google' };
const microsoft: Provider = { kind: 'button', light: microsoftLight, dark: microsoftDark, alt: 'Sign in with Microsoft' };

const byName = new Map<string, Provider>([
	['google', google],
	['microsoft', microsoft],
	['entra id', microsoft],
	['microsoft entra id', microsoft],
	['azure ad', microsoft],
	['gitlab', { kind: 'logo', light: gitlab, size: 'size-10 -m-3' }],
	['okta', { kind: 'lockup', light: oktaBlack, dark: oktaWhite, size: 'h-7 w-auto -mx-1.5' }],
	['auth0', { kind: 'lockup', light: auth0Black, dark: auth0White, size: 'h-7 w-auto -mx-1.5' }],
	['keycloak', { kind: 'logo', light: keycloak }],
	['authentik', { kind: 'logo', light: authentikColor, dark: authentikWhite }]
]);

/** The provider an `oidc_name` names, matched case-insensitively. */
export function provider(name: string): Provider | undefined {
	return byName.get(name.trim().toLowerCase());
}
