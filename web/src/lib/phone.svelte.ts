import { MediaQuery } from 'svelte/reactivity';

/*
 * The phone layout (T-166): below Tailwind's `md` breakpoint, the width at
 * which the Rail already hides. Pages branch on `phone.current` and render
 * their phone views; at `md` and up they render the desktop markup untouched.
 */
export const phone = new MediaQuery('(max-width: 767px)', false);

/** UI state shared by the phone views: the sheets the shell owns. */
class PhoneUi {
	/** The Filters sheet: closed, open, or open with search focused. */
	filters = $state<false | 'open' | 'search'>(false);
	/** The ticket whose "Move to…" sheet is open. */
	move = $state<number | null>(null);
	/** The project switcher sheet. */
	projects = $state(false);
}
export const phoneUi = new PhoneUi();
