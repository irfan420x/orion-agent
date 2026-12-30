// Construct a private object handle per snapshot. Its references point to the actual
// DOM nodes. Never resolve an old reference to a new node, even with the same id.
({offset, text_offset, prefix}) => {
  const compact = s => String(s || "").trim().replace(/\s+/g, " ");
  const locationAtRead = location.href;
  const selector = 'input,textarea,select,button,a[href],[role=button],[role=link],[role=checkbox],[role=tab],[contenteditable=true]';
  const outer = root => root.host || root.defaultView?.frameElement;
  const visible = el => {
    const container = outer(el.getRootNode());
    if (container && !visible(container)) return false;
    if (!el.isConnected || el.closest('[hidden],[inert],[aria-hidden=true]')) return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0 &&
      el.checkVisibility({checkOpacity:true, checkVisibilityCSS:true});
  };
  const caption = el => {
    const ids = (el.getAttribute('aria-labelledby') || "").split(/\s+/);
    const refer = ids.map(id => id ? el.getRootNode().getElementById(id)?.innerText : '').join(' ');
    const labels = Array.from(el.labels || [], x => x.innerText).join(' ');
    const input = el.tagName === 'INPUT';
    const title = input && /^(button|submit|reset)$/.test(el.type) ? el.value : null;
    const body = el.matches('button,a,[role=button],[role=link],[role=tab]') ? el.innerText : "";
    return [refer, el.getAttribute("aria-label"), labels, title, body, el.placeholder,
            el.title, el.querySelector("img")?.alt, el.name].map(compact).find(Boolean) || "";
  };
  const kind = el => el.getAttribute("role") || (el.tagName === "INPUT" ? el.type : el.tagName.toLowerCase());
  // Bind an action to the surrounding record. Keep this fingerprint
  // inside the snapshot handle. Never return field values in a tool result.
  const record = el => el.closest('tr,li,article,[role=row],[role=listitem],[data-id],[data-key]') || el.parentElement;
  function context(el) {
    const node = record(el);
    if (!node) return "";
    const text = [];
    const walk = node.ownerDocument.createTreeWalker(node, NodeFilter.SHOW_TEXT);
    let n;
    while ((n = walk.nextNode())) {
      const parent = n.parentElement;
      if (parent && !el.contains(parent) &&
          !parent.closest("script,style,input,textarea,select,[contenteditable],[hidden]"))
        text.push(compact(n.nodeValue));
    }
    return [node.id, node.getAttribute("data-key"), node.getAttribute("data-id"), text];
  }
  function identity(el) {
    return JSON.stringify([kind(el), caption(el), el.id, el.name, el.type, el.href,
      el.form?.action, el.form?.id, el.formAction, el.formTarget, el.formMethod, el.target,
      el.tagName === "BUTTON" ? el.value : null, el.maxLength,
      el.tagName === "SELECT" ? Array.from(el.options, o => [o.label, o.value, o.matches(":disabled")]) : null, el.getAttribute("autocomplete"), el.getAttribute("data-id"),
      el.closest('[data-id]')?.getAttribute('data-id'), el.closest('fieldset')?.querySelector('legend')?.innerText,
      el.checked, el.getAttribute('aria-checked'), el.getAttribute('aria-selected'), el.disabled,
      el.getAttribute('aria-disabled'), el.readOnly, context(el)]);
  }
  function restriction(el) {
    const name = caption(el);
    if (!name || name.length > 160) return "Needs a concise accessible name";
    if (el.matches(":disabled,[aria-disabled=true]") || el.readOnly) return "Disabled or read only";
    const hint = [name, el.id, el.name, el.autocomplete, el.placeholder, el.type].join(' ');
    if (/password|passcode|one.time|verification.code|\botp\b|\bpin\b|security.code|card.number|cc-|cvc|cvv|captcha|secret|token|পাসওয়ার্ড|ওটিপি/i.test(hint)
       || el.matches('[type=file],[type=password],[contenteditable=true]')) return "Private or unsupported field";
    if (el.closest('a[download]') || el.matches('input[type=reset],button[type=reset]')) return "Owner action";
    if (el.matches('a') && !/^https:/.test(el.protocol)) return "Unsupported link";
    const search = el.form && (el.form.getAttribute("role") === "search" || el.form.querySelector('input[type=search]'));
    if ((el.form && el.type === "submit" && !search) ||
        /sign\s*up|register|create (an? )?account|subscribe|delete|purchase|buy now|pay now|place order|agree|accept terms|confirm order|send money|authorize|complete registration/i.test(name))
      return "Owner confirmation";
    return "";
  }
  // Same-origin documents only. Cross-origin and sandboxed frames
  // have no accessible contentDocument. Closed roots stay private.
  function elements() {
    const found = [];
    const roots = [document];
    for (const root of roots) {
      for (const el of root.querySelectorAll("*")) {
        if (el.shadowRoot) roots.push(el.shadowRoot);
        if (el.tagName === "IFRAME" && el.contentDocument &&
            (el.contentDocument.URL === "about:srcdoc" ||
             el.contentDocument.location.origin === location.origin)) roots.push(el.contentDocument);
        if (el.matches(selector) && visible(el)) found.push(el);
      }
    }
    return found;
  }
  const scope = el => {
    let root = el.getRootNode();
    const path = [];
    while (outer(root)) {
      const host = outer(root);
      path.push(host);
      root = host.getRootNode();
    }
    return root === document ? path : null;
  };
  const storedValue = el => el.matches("input,textarea,select") ? el.value : null;
  const key = el => kind(el) + "\n" + caption(el).toLowerCase();
  const rows = elements();
  const counts = new Map();
  for (const el of rows) counts.set(key(el), (counts.get(key(el)) || 0) + 1);
  const refs = new Map();
  const controls = rows.slice(offset, offset + 32).map((el, i) => {
    const name = caption(el).slice(0, 160);
    const state = {kind: kind(el), name};
    const reason = restriction(el) || (counts.get(key(el)) !== 1 ? "Ambiguous name" : "");
    if (reason) return {...state, manual: reason};
    const ref = "e" + prefix + String(i).padStart(2,"0");
    const path = scope(el);
    if (!path) return {...state, manual:"Detached context"};
    if (path.length) state.scope = path.map(node => node.tagName.toLowerCase());
    refs.set(ref, {el, path, signature:identity(el), parent:el.parentNode, value:storedValue(el)});
    if (el.tagName === 'SELECT') state.options = Array.from(el.options).slice(0,20).map(x => x.label.slice(0,80));
    if (el.matches('input[type=checkbox],input[type=radio]')) state.checked = el.checked;
    return {...state, ref};
  });
  // Skip input values, contenteditable text and hidden subtrees.
  const walker = document.createTreeWalker(document.body || document.documentElement, NodeFilter.SHOW_TEXT);
  let text = "", visited = 0, node;
  while ((node = walker.nextNode()) && ++visited <= 30000 && text.length < text_offset + 2201) {
    const el = node.parentElement;
    if (!el || el.closest("script,style,textarea,input,select,noscript,[contenteditable]") || !visible(el)) continue;
    const word = compact(node.textContent);
    if (word) text += (text ? " " : "") + word;
  }
  const view = {title:document.title.slice(0,140), origin:location.origin, controls,
    total:rows.length, text:text.slice(text_offset,text_offset+2200), more_text:text.length > text_offset + 2200};
  let expected;
  const fail = msg => { throw Error(msg); };
  function attached(row) {
    const path = scope(row.el);
    return path && path.length === row.path.length && path.every((node,i) => node === row.path[i]);
  }
  function guard(row, name) {
    if (!row || location.href !== locationAtRead) fail("stale");
    const {el, signature, parent} = row;
    if (!attached(row) || storedValue(el) !== row.value || !visible(el) || parent !== el.parentNode || signature !== identity(el) ||
        caption(el) !== name || restriction(el)) fail("changed");
    if (elements().filter(x => key(x) === key(el)).length !== 1) fail("ambiguous");
    return el;
  }
  function hit(el) {
    const b = el.getBoundingClientRect();
    const x = b.x + b.width / 2, y = b.y + b.height / 2;
    const root = el.getRootNode();
    const top = root.elementFromPoint(x,y);
    // Check the projected point through each containing iframe or shadow host.
    let px=x, py=y;
    for (const host of scope(el) || []) {
      if (host.tagName === "IFRAME") {
        const rect = host.getBoundingClientRect();
        if (Math.abs(rect.width-host.offsetWidth)>1 || Math.abs(rect.height-host.offsetHeight)>1)
          fail("covered");
        px += rect.left+host.clientLeft;
        py += rect.top+host.clientTop;
      }
      if (host.getRootNode().elementFromPoint(px,py) !== host) fail("covered");
    }
    if (!top || !(top === el || el.contains(top)) || (top !== el && top.closest(selector) !== el))
      fail("covered");
    return [x,y];
  }
  // Only preparation may suspend. A backgrounded tab or a cancelled
  // Playwright evaluation must never leave a future click/write scheduled.
  let prepared;
  async function prepare(args) {
    const row = refs.get(args.ref);
    const el = guard(row, args.name);
    el.scrollIntoView({behavior:"instant", block:"center", inline:"nearest"});
    const frame = () => new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(Error("unstable")), 1200);
      requestAnimationFrame(() => { clearTimeout(timer); resolve(); });
    });
    await frame();
    const a = hit(el);
    await frame();
    const b = hit(guard(row, args.name));
    if (Math.hypot(a[0]-b[0],a[1]-b[1]) > 0.5) fail("moving");
    prepared = {row, point:b};
  }
  function act({op, args}) {
    const ready = prepared;
    prepared = null;
    const row = refs.get(args.ref);
    if (!ready || ready.row !== row) fail("stale");
    const el = guard(row, args.name);
    const realm = el.ownerDocument.defaultView;
    const stableHit = () => {
      const point = hit(guard(row, args.name));
      if (Math.hypot(ready.point[0]-point[0],ready.point[1]-point[1]) > 0.5) fail("moving");
      return point;
    };
    const b = stableHit();
    // Invoke the checked node in this same JS turn. No global mouse coordinates,
    // focus-relative keystrokes or fallback activation if a site ignores it.
    if (op === "click") {
      el.focus({preventScroll:true});
      stableHit();
      if (args.pointer) {
        // Optional DOM events for widgets that require pointerdown. Never
        // fall back to a second click or use a coordinate after mutation.
        for (const phase of ["pointerdown","pointerup"]) {
          if (!el.dispatchEvent(new realm.PointerEvent(phase, {
            bubbles:true, composed:true, cancelable:true, pointerType:"mouse",
            clientX:b[0], clientY:b[1], buttons:phase === "pointerdown" ? 1 : 0
          }))) return {dispatched:true, verified:false, cancelled:true, verify:"Pointer event cancelled. Inspect before continuing."};
          stableHit();
        }
      }
      realm.HTMLElement.prototype.click.call(el);
      return {dispatched:true, verified:false, verify:"Use look to verify the outcome before continuing."};
    }
    if (op === "select") {
      if (!(el instanceof realm.HTMLSelectElement) || el.multiple) fail("wrong_type");
      const choices = Array.from(el.options).filter(o => o.label === args.label && !o.matches(':disabled'));
      if (choices.length !== 1) fail("invalid_choice");
      el.selectedIndex = choices[0].index;
      expected = () => el.selectedOptions[0] === choices[0] && choices[0].label === args.label;
    } else {
      if (!(el instanceof realm.HTMLTextAreaElement || (el instanceof realm.HTMLInputElement &&
          /^(text|search|url|tel|email)$/.test(el.type)))) fail("wrong_type");
      const next = (args.append ? el.value : "") + args.text;
      if ((el.maxLength >= 0 && next.length > el.maxLength) ||
          (el.tagName === "INPUT" && /[\r\n]/.test(next))) fail("invalid_length");
      el.focus({preventScroll:true});
      if (el.getRootNode().activeElement !== el) fail("focus");
      if (args.keyboard && (args.text.length > 80 || /[\x00-\x1f\x7f]/.test(args.text))) fail("invalid_length");
      const proto = el.tagName === "INPUT" ? realm.HTMLInputElement.prototype : realm.HTMLTextAreaElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(proto, "value").set;
      const focused = () => el.getRootNode().activeElement === el &&
        row.path.every(host => host.getRootNode().activeElement === host);
      let value = args.append ? el.value : "";
      for (const text of (args.keyboard ? Array.from(args.text) : [args.text])) {
        if (!focused()) fail("focus");
        hit(guard(row, args.name));
        if (args.keyboard && !el.dispatchEvent(new realm.KeyboardEvent("keydown",
            {key:text, bubbles:true, composed:true, cancelable:true}))) fail("focus");
        if (!focused()) fail("focus");
        // keydown can replace or repurpose a still-focused input.
        if (args.keyboard) hit(guard(row, args.name));
        const ev = new realm.InputEvent("beforeinput", {bubbles:true, cancelable:true, inputType:"insertText", data:text});
        if (!el.dispatchEvent(ev) || !focused()) fail("focus");
        hit(guard(row, args.name));
        value += text;
        setter.call(el, value);
        row.value = el.value;
        el.dispatchEvent(new realm.InputEvent("input",
          {bubbles:true, composed:true, inputType:"insertText", data:text}));
        if (args.keyboard) {
          if (!focused()) fail("focus");
          hit(guard(row, args.name));
          el.dispatchEvent(new realm.KeyboardEvent("keyup", {key:text, bubbles:true, composed:true}));
        }
      }
      expected = () => el.value === next.replace(/\r\n?/g,"\n");
    }
    if (op === "select") el.dispatchEvent(new realm.Event("input",{bubbles:true}));
    if (verify(args.ref)) el.dispatchEvent(new realm.Event("change",{bubbles:true}));
    return {dispatched:true};
  }
  function verify(ref) {
    const row = refs.get(ref);
    return !!(row && attached(row) && row.el.isConnected && row.parent === row.el.parentNode &&
              identity(row.el) === row.signature && location.href === locationAtRead && expected?.());
  }
  return {view, prepare, act, verify};
}
