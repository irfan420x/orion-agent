package tools

// r306 lane A: actionability pre-gate for DOM click/type/scroll
// selector targeting (night order 6d70dcb7; Lyra research
// 9c5e58cf: observe -> actionability gate -> act once -> effect
// verdict -> fail fast; Playwright exactly-one / receives-events
// / enabled legs).
//
// Root cause (census muse-notes 2026-12-17-306a, main 479cf5bc):
// visible/enabled/editable were already gated in find()/validate(),
// but (1) the selector path used querySelector — first match wins
// silently, and snapshot selectors can collide (duplicate #id,
// nth-of-type path capped at 6 parts); (2) no hit-target check
// existed anywhere (zero elementFromPoint in main or any pending
// browser branch), so DOM click()/focus+setter acted through
// modal/consent overlays and on pointer-events:none elements.
//
// Shape: find306 wraps find() with a bounded exactly-one scan
// (TreeWalker + matches, same 20000 visited cap as candidates();
// querySelectorAll would materialise every match on a hostile
// page) and fails closed on overflow. gate306 runs after
// scrollIntoView + second validate(), same JS turn as the act:
// elementFromPoint at the rect centre must be the element, a
// descendant (child span), or an ancestor (label wrap, shadow
// host); :disabled (fieldset[disabled] ancestor, which the
// .disabled IDL does not reflect) refuses for the element and
// its labeled control. Scroll gets exactly-one only — scrolling
// to a covered element is legitimate. Refusals name no page
// content. No retry loop: fail fast, snapshot/dismiss guidance.
//
// Residuals: centre-point only (partially covered element with
// free centre passes, as in Playwright); stability/animation not
// gated (single JS turn, no wait loop by design).

// actionGate306Def is injected after browserFindScript in the
// click/type/scroll scripts; makeGate306 closes over find and
// labeledControl from that script.
const actionGate306Def = `
/*actiongate306-start*/
  const makeGate306 = (find, labeledControl) => {
    const find306 = (selector, text) => {
      if (!selector) return find(selector, text);
      let count = 0, visited = 0;
      const walker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_ELEMENT);
      let node;
      while ((node = walker.nextNode())) {
        if (++visited > 20000)
          return {error: "page too large to prove selector " + selector + " matches exactly one element; snapshot first"};
        let m = false;
        try { m = node.matches(selector); } catch (e) { return find(selector, text); }
        if (m && ++count > 1)
          return {error: count + "+ elements match selector " + selector + "; refusing to act on the first match — use a more specific selector from snapshot"};
      }
      if (count === 0) {
        // r381 tag fallback: a simple tag[attr] guess with the
        // right attribute but wrong tag (input[name=q] vs the
        // textarea[name=q] search box, Atlas c62b498d live DDG
        // fail) retries the attribute part alone, exactly-one
        // any-tag match only. The fallback element returns via
        // find() and flows through every downstream leg
        // unchanged (origin, visibility, passwordGuard,
        // editable/type denylist, escape checks, gate306) —
        // password fields stay refused there. Zero fallback
        // matches keep the original error; ambiguity refuses.
        const fb = /^[a-zA-Z][a-zA-Z0-9-]*(\[[^\]]+\])$/.exec(selector);
        if (fb) {
          let fcount = 0, fvisited = 0;
          const fwalker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_ELEMENT);
          let fnode;
          while ((fnode = fwalker.nextNode())) {
            if (++fvisited > 20000)
              return {error: "page too large to prove selector " + fb[1] + " matches exactly one element; snapshot first"};
            let fm = false;
            try { fm = fnode.matches(fb[1]); } catch (e) { return find(selector, text); }
            if (fm && ++fcount > 1)
              return {error: fcount + "+ elements match selector " + fb[1] + "; refusing to act on the first match — use a more specific selector from snapshot"};
          }
          if (fcount === 1) return find(fb[1], text);
        }
      }
      return find(selector, text);
    };
    const gate306 = el => {
      try {
        if (el.matches(":disabled")) return "element is disabled";
        const control = labeledControl(el);
        if (control && control !== el && control.matches(":disabled"))
          return "labeled control is disabled";
      } catch (e) {}
      const r = el.getBoundingClientRect();
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      if (!hit || !(hit === el || el.contains(hit) || hit.contains(el)))
        return "element is covered by another element at its centre (overlay/banner/modal) or outside the viewport; dismiss the overlay or snapshot again";
      return "";
    };
    return {find306, gate306};
  };
  const {find306, gate306} = makeGate306(find, labeledControl);
/*actiongate306-end*/
`
