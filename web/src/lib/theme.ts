import { setTheme, theme } from 'mode-watcher';

/**
 * Board themes. The default (no `data-theme`) matches the site; Classic is the
 * original dispatch board. The choice is per browser, like light/dark: mode-watcher
 * stores it and sets `<html data-theme>` before the first paint.
 */
export const themes = [
	{ value: '', label: 'cutie' },
	{ value: 'classic', label: 'Classic' }
] as const;

export const modes = [
	{ value: 'light', label: 'Light' },
	{ value: 'dark', label: 'Dark' },
	{ value: 'system', label: 'System' }
] as const;

/** The current theme, normalised: anything but `classic` is the default. */
export function currentTheme(): '' | 'classic' {
	return theme.current === 'classic' ? 'classic' : '';
}

export function toggleTheme() {
	setTheme(currentTheme() === 'classic' ? '' : 'classic');
}
