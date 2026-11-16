/**
 * The server's ticket body limit, in UTF-8 bytes: engine.MaxBody in
 * internal/engine/ops.go. TestWebBodyLimit (internal/engine/limits_test.go)
 * fails if the two differ.
 */
export const MAX_BODY = 524288;

export const BODY_LIMIT_HINT = 'Over the 512 KiB limit: link to large logs or files instead.';

/**
 * Whether a body is over the limit. Call it on submit only, never per
 * keystroke: the length bounds settle most bodies without encoding (UTF-8
 * takes 1–3 bytes per UTF-16 code unit).
 */
export function bodyTooBig(s: string): boolean {
	if (s.length > MAX_BODY) return true;
	if (s.length * 3 <= MAX_BODY) return false;
	return new TextEncoder().encode(s).length > MAX_BODY;
}
