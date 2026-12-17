package tools

// r308 lane B: Playwright stable leg for DOM click/type
// (census muse-notes 2026-12-17-308b, main 528b6c90).
//
// Root cause: exactly-one/hit-target are pending actiongate306
// (48f0a608) and visible/enabled/editable were already gated in
// main, but stability was genuinely open — 306 named it residual
// ("stability/animation not gated, single JS turn"). Click/type
// acted in the same JS turn as scrollIntoView, so a sliding
// drawer/carousel, smooth-scroll, entrance animation or late
// layout shift was clicked/filled mid-motion; DOM click() lands
// wherever the element ends up, unlike a human press.
//
// Shape: waitStable308 samples getBoundingClientRect until two
// consecutive samples agree within 0.5px at least ~34ms apart
// (two nominal frames, Playwright's definition), hard deadline
// 1000ms. Timer polling, not requestAnimationFrame: RAF never
// fires in a hidden/background tab and would hang the action or
// false-refuse, while timer samples force layout and reflect
// CSS-animation transforms. Deadline expiry, detachment, or
// zero-size is a typed refusal naming no page content — bounded
// auto-wait, timeout is a fail-fast verdict, never silent force.
// BiDi evaluate already sets awaitPromise:true, so the async
// script needs no transport change. Callers re-run validate()
// after the wait: the wait is a mutation window (origin move,
// credential injection, disable/retarget) and the guards must be
// authoritative in the same turn as the act. Scroll is not gated:
// scrolling to a moving element is legitimate (306 made the same
// call for hit-target).
//
// Rebased r311 onto main 16cd33dc (actiongate306+readback309
// promoted): union applied exactly as prescribed below, gate306
// runs before and after the wait, checked309/readback309 kept.
//
// Union warning (browser_session.go): actiongate306 touches
// find306/gate306 and human307b touches the act lines. Promote by
// union, not whole-file; order must stay find -> validate ->
// scroll -> validate -> [gate306] -> waitStable308 -> validate ->
// [gate306 again] -> act. Dropping the post-wait validate
// re-opens the mutation window.
//
// Residual: background-tab timer throttling can stretch the wall
// time of one poll interval past the deadline check; the loop
// still terminates on the first wake after the deadline.

const stable308Def = `
/*stable308-start*/
  const waitStable308 = async (el, budgetMs, intervalMs) => {
    const budget = budgetMs > 0 ? budgetMs : 1000;
    const interval = intervalMs > 0 ? intervalMs : 34;
    const deadline = Date.now() + budget;
    let prev = null;
    for (;;) {
      if (!el.isConnected)
        return "element is no longer in the page; snapshot again";
      const r = el.getBoundingClientRect();
      if (r.width <= 0 || r.height <= 0) return "element is not visible";
      const cur = [r.left, r.top, r.width, r.height];
      if (prev && cur.every((v, k) => Math.abs(v - prev[k]) <= 0.5))
        return "";
      prev = cur;
      if (Date.now() >= deadline)
        return "element is not stable (still moving/animating after " +
          budget + "ms); wait for the page to settle, snapshot again";
      await new Promise(res => setTimeout(res,
        Math.min(interval, Math.max(1, deadline - Date.now()))));
    }
  };
/*stable308-end*/
`
