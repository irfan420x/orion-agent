package tools

// r383 lane A: click-by-text caption for value-caption inputs.
//
// Root cause: chain click (oneturn379b) after a type leg can
// only click by text — the single selector field is consumed by
// the type leg. find()'s labelOf treated every INPUT as
// editable (label = aria-label||placeholder||name), snapshot
// label() had the same hole, and describe() blanked editable
// text. The authored caption of
// <input type=submit|button|reset value="Search"> was therefore
// invisible in snapshot and unclickable by its visible caption,
// forcing an extra snapshot+selector step or a failed click on
// classic search forms. <button> (textContent) and aria-label
// already worked; only value-caption inputs failed.
//
// caption383 reads getAttribute("value") — the authored
// caption — for submit/button/reset inputs only. It never
// reads the el.value property and never exposes text, search,
// or password field values. Wired after aria-label (accessible
// name precedence preserved) into snapshot label(), find
// labelOf, and describe(); every downstream guard (origin,
// passwordGuard, gate306, escape checks) runs unchanged.

const submitVal383Def = `
/*submitval383-start*/
  const caption383 = el => {
    if (!el || el.tagName !== "INPUT" || !el.getAttribute) return "";
    const t = String(el.getAttribute("type") || "").toLowerCase();
    if (t !== "submit" && t !== "button" && t !== "reset") return "";
    return String(el.getAttribute("value") || "");
  };
/*submitval383-end*/
`
