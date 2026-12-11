/*
 * Shared classes for the phone screens (T-166), so rows, sheets and buttons
 * look the same in every section. Tokens only: dark mode follows.
 */
/** A card holding rows. */
export const rows = 'overflow-hidden rounded-[14px] border border-hairline bg-surface';
/** One tappable row in `rows`. */
export const row = 'flex min-h-[56px] w-full items-center gap-2.5 border-b border-hairline/70 py-2 pr-3 pl-4 text-left last:border-b-0';
export const primary = 'flex h-[50px] w-full items-center justify-center gap-2 rounded-xl bg-primary text-[16px] font-semibold text-primary-foreground disabled:opacity-50';
export const secondary = 'flex h-[50px] w-full items-center justify-center gap-2 rounded-xl border border-hairline bg-surface text-[16px] font-medium disabled:opacity-50';
export const danger = 'flex h-[50px] w-full items-center justify-center rounded-xl bg-destructive text-[16px] font-semibold text-white disabled:opacity-50';
export const field = 'flex flex-col gap-1.5 text-[15px] font-medium';
export const input = 'h-12 w-full rounded-[10px] border border-hairline bg-transparent px-3.5 text-[16px] font-normal outline-none focus:border-signal disabled:text-muted-ink';
export const hint = 'text-[14px] font-normal text-muted-ink';
/** A segmented control's track and its options (aria-checked or aria-pressed marks the one on). */
export const seg = 'grid rounded-[10px] bg-muted p-[3px] brut:p-0';
export const segOpt = 'h-10 rounded-lg text-[15px] aria-checked:bg-surface aria-checked:font-semibold aria-checked:shadow-sm aria-pressed:bg-surface aria-pressed:font-semibold aria-pressed:shadow-sm';
/** A warning box inside a sheet (what a removal does). */
export const warn = 'rounded-xl bg-destructive/10 px-4 py-3.5 text-[15px] text-ink';
/** Definition list of details in a sheet. */
export const dl = 'grid grid-cols-[104px_minmax(0,1fr)] gap-y-2 text-[15px]';
/** The header action of a screen (Add, Invite...). */
export const action = 'h-10 rounded-[10px] bg-primary px-3.5 text-[15px] font-semibold text-primary-foreground';
