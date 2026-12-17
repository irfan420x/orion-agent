package tools

import "fmt"

// r309 lane B: DOM type/click effect read-back verdict (Lyra
// 9c5e58cf: the verdict belongs in the action result; Playwright
// fill/check assert end state, not dispatch). Type returned
// ok:true unconditionally: a <select> value with no matching
// option, a sanitised number/date input, maxlength truncation
// or a framework controlled component reverting on the input
// event all landed nothing while the model believed the fill
// and submitted or snapshot-probed blind. Click on a
// checkbox/radio likewise carried no checked state, so a
// handler that reverted the toggle was invisible. Mirrors the
// atspiact308 desktop set_text pattern: compare inside the
// page, return only booleans and lengths — the held value
// never leaves the page (it may not be what was typed).
// Mismatch is not a refusal: the act already happened, so the
// result carries verified=no with lengths and the next step,
// never bare success and never a blind repeat.
//
// r325b: line endings are normalized (CRLF and lone CR -> LF) on
// both sides before comparing. A textarea value IDL normalizes
// newlines on set, so a multi-line type with CRLF/CR endings
// landed perfectly yet read back byte-different and reported
// verified=no — a false negative costing a snapshot probe or a
// blind re-type. Normalization does not mask genuine transforms:
// a single-line input stripping the newline, a trailing newline
// gained/lost, or any content change still mismatches. Reported
// lengths are the normalized lengths, so verified=yes always has
// held == expected.

// readback309Def is injected into the click and type scripts
// after the find script (checked309 uses its labeledControl).
const readback309Def = `
/*readback309-start*/
  const readback309 = (el, value) => {
    const norm325b = s => String(s).replace(/\r\n?/g, "\n");
    const held = norm325b(el.isContentEditable
      ? String(el.textContent || "")
      : String(el.value === undefined || el.value === null ? "" : el.value));
    const expected = norm325b(value);
    return {verified: held === expected, held: held.length, expected: expected.length};
  };
  const checked309 = el => {
    const control = labeledControl(el);
    const c = (control && control !== el) ? control : el;
    const type = String(c.getAttribute && c.getAttribute("type") || "").toLowerCase();
    if (c.tagName === "INPUT" && (type === "checkbox" || type === "radio"))
      return {checked: !!c.checked};
    const aria = c.getAttribute && c.getAttribute("aria-checked");
    if (aria === "true" || aria === "false") return {checked: aria === "true"};
    return {};
  };
/*readback309-end*/
`

// r389b typelean: verdict prose compressed (47/173/89 ->
// 26/~102/64 chars at 11-char value); markers, lengths and
// no/unknown next-step guidance preserved, typed text never echoed.
// browserTypeVerdict309 renders the type read-back. A nil
// verified (page reply without the leg) is honest unknown,
// never assumed landed.
func browserTypeVerdict309(verified *bool, held, expected int) string {
	if verified == nil {
		return " verified=unknown (not read back); snapshot before submitting."
	}
	if *verified {
		return fmt.Sprintf(" verified=yes (%d chars).", held)
	}
	return fmt.Sprintf(" verified=no (holds %d of %d chars — page rejected/transformed it); snapshot, do not submit blindly.", held, expected)
}

// browserClickChecked309 renders the post-click toggle state;
// empty for non-toggle targets.
func browserClickChecked309(checked *bool) string {
	if checked == nil {
		return ""
	}
	return fmt.Sprintf(" Now checked=%v.", *checked)
}
