package tools

// r649 browser gap #4: awaiting-owner code-entry handoff.
//
// Root cause: email/SMS-code login (benchmark 4df03ca7 step 1)
// had no awaiting-owner state. ask_user_question returns its
// answer to the model (history/transcript), browser type would
// carry the code again in args + approval card, and the
// credential guard refuses OTP fields — every path leaked or
// refused. The answered-edit also echoed typed answers into
// chat, and the 30s session timeout cannot hold an owner
// fetching a code from email.
//
// Slice: browser action enter_code (selector + expect_origin,
// NO value — the model never sees the code). Own approval card
// every time (never ordinary, never rides/creates the r647
// grant). Execute verifies lease + tab origin BEFORE asking,
// asks the owner through the secret question transport
// (answered-edit hidden, consumed reply starts no turn),
// re-verifies origin after the wait, then fills only a
// code-evidenced field via an in-page guard that refuses
// password/payment/email/username targets. One-shot, 3m TTL,
// bound chat+origin+selector, fail-closed on
// mismatch/expire/decline/bad shape. The code appears only in
// the evaluate script sent to the bound page itself — never in
// args, card, result, history, logs or errors.
//
// Pure core (state machine + validation + orchestration with
// injected seams) is platform-independent (Windows-ready);
// wiring below is the thin session/transport layer. Residuals:
// the owner's own typed Telegram message remains in chat
// (one-time short-lived code); DOM-setter fill, not trusted
// key events; type only, never submits — the model clicks the
// verify button next and snapshots to verify logged-in state.
//
// r657: split OTP inputs (maxlength=1 sibling boxes) are
// distributed one char per box, all validated before any fill,
// exact box/code count or nothing typed; decline phrases
// (EN + Bengali roman/script, code-shaped ones like "batil")
// abort in validateOwnerCode649, never type.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/permissions"
)

// codeHandoffTTL649 bounds the owner's answer window: long
// enough to fetch an email/SMS code, short enough that a stale
// handoff cannot be answered into a later page state.
const codeHandoffTTL649 = 3 * time.Minute

// codeHandoff649 is the awaiting-owner state for one enter_code
// call. Single-use: the first answer attempt (good or bad)
// spends it, so a wrong/declined/expired answer can never be
// retried into the same binding — a fresh card is required.
type codeHandoff649 struct {
	chatID   int64
	origin   string
	selector string
	expires  time.Time
	spent    bool
}

func beginCodeHandoff649(chatID int64, origin, selector string, now time.Time) (*codeHandoff649, error) {
	if chatID == 0 {
		return nil, errors.New("enter_code needs a Telegram chat: this run has no chat in its context")
	}
	if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://") {
		return nil, errors.New("enter_code needs a real site origin, not about:blank")
	}
	if strings.TrimSpace(selector) == "" {
		return nil, errors.New("enter_code needs selector (from snapshot)")
	}
	return &codeHandoff649{chatID: chatID, origin: origin, selector: selector,
		expires: now.Add(codeHandoffTTL649)}, nil
}

// answer649 validates the owner's reply against the binding and
// returns the normalized code. Errors never echo the reply.
func (h *codeHandoff649) answer649(chatID int64, origin, raw string, now time.Time) (string, error) {
	if h == nil || h.spent {
		return "", errors.New("enter_code handoff already spent; approve a fresh enter_code")
	}
	h.spent = true
	if chatID != h.chatID || origin != h.origin {
		return "", errors.New("enter_code handoff binding mismatch; nothing typed")
	}
	if now.After(h.expires) {
		return "", errors.New("enter_code handoff expired; nothing typed — approve a fresh enter_code")
	}
	return validateOwnerCode649(raw)
}

// declineStrong657 are words that alone mean "do not type"
// (EN + Bengali roman/script). Several are code-shaped
// ("batil", "nope", "abort" pass 4-12 alnum), so the decline
// check must run before the shape check (r657).
var declineStrong657 = map[string]bool{
	"no": true, "nope": true, "nah": true, "never": true,
	"cancel": true, "cancelled": true, "canceled": true,
	"abort": true, "quit": true, "stop": true, "decline": true,
	"declined": true, "deny": true, "denied": true, "reject": true,
	"rejected": true, "skip": true, "dont": true, "don't": true,
	"na": true, "batil": true, "forget": true, "not": true, "bondho": true, "korona": true,
	"thak": true, "thanks": true, "bad": true, "👎": true, "❌": true,
	"না": true, "বাতিল": true, "বাদ": true, "বন্ধ": true, "থাক": true,
}

// declineFiller657 may accompany a strong word ("please cancel
// it", "batil koro", "করো না") but never declines alone.
var declineFiller657 = map[string]bool{
	"please": true, "it": true, "now": true, "thanks": true,
	"thank": true, "you": true, "do": true, "leave": true, "koro": true, "karo": true,
	"chai": true, "lagbe": true, "hobe": true,
	"dao": true, "dau": true, "code": true, "otp": true,
	"pin": true, "this": true, "ami": true,
	"করো": true, "চাই": true, "লাগবে": true, "হবে": true, "দাও": true,
}

// isDecline657 reports whether the owner's reply is a decline
// phrase, punctuation-insensitive ("-" is a separator too,
// r664 Vega 72413c82: "no-thanks" was typed). Any strong or
// filler token anywhere declines — filler-only ("thank you",
// "please", "koro"), extra-token ("cancel this", "ami batil
// chai") and decline+digits ("no 123456", "code 123456") all
// refuse; safety over convenience, the owner is re-asked and
// nothing is typed. A single code token merely starting with
// a decline word ("no1234", "cancel1", "batil123") is not in
// the set and still passes, as do split codes ("123 456",
// "12-34-56": digit tokens only).
func isDecline657(raw string) bool {
	norm := strings.Map(func(r rune) rune {
		switch r {
		case '.', ',', '!', '?', ';', ':', '।', '"', '(', ')', '-':
			return ' '
		}
		return r
	}, strings.ToLower(strings.TrimSpace(raw)))
	for _, tok := range strings.Fields(norm) {
		if declineStrong657[tok] || declineFiller657[tok] {
			return true
		}
	}
	return false
}

// validateOwnerCode649 normalizes an owner-typed one-time code:
// spaces/hyphens stripped, 4-12 alphanumerics. Decline phrases
// refuse before the shape check ("cancel"/"batil" code-shaped).
func validateOwnerCode649(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if isDecline657(trimmed) {
		return "", errors.New("owner declined the code entry; nothing typed")
	}
	var b strings.Builder
	for _, r := range trimmed {
		if r == ' ' || r == '-' || r == '\t' {
			continue
		}
		b.WriteRune(r)
	}
	code := b.String()
	if len(code) < 4 || len(code) > 12 {
		return "", errors.New("owner reply is not a one-time code (want 4-12 letters/digits); nothing typed")
	}
	for _, r := range code {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return "", errors.New("owner reply is not a one-time code (want 4-12 letters/digits); nothing typed")
		}
	}
	return code, nil
}

// runCodeHandoff649 is the pure orchestration: verify origin,
// ask owner, validate against the binding, re-verify origin
// (the tab may have moved during the wait), type once. Any
// failure before typeCode means the code is never typed.
func runCodeHandoff649(ctx context.Context, h *codeHandoff649,
	ask func(context.Context) (string, error),
	verifyOrigin func(context.Context) error,
	typeCode func(context.Context, string) (string, error),
	now func() time.Time) (string, error) {
	if err := verifyOrigin(ctx); err != nil {
		return "", err
	}
	raw, err := ask(ctx)
	if err != nil {
		return "", err
	}
	code, err := h.answer649(h.chatID, h.origin, raw, now())
	if err != nil {
		return "", err
	}
	if err := verifyOrigin(ctx); err != nil {
		return "", err
	}
	return typeCode(ctx, code)
}

// enterCodeScript649 fills the bound code field in-page. The
// guard is the inverse of the type credential guard: the target
// must carry code evidence (one-time-code autocomplete or a
// code/otp/verification hint) and must not be a
// password/payment/email/username field, nor sit in a form
// containing a password/payment field. Origin is re-checked
// in-page immediately before the fill. Returns tag/held-length
// only — never the value.
//
// r657 multi-box: a selector matching N inputs, or one
// maxlength=1 input with maxlength=1 siblings in its
// container/form, is a split OTP group. Box count must equal
// code length exactly and every box passes the guards before
// any char is filled (mismatch = nothing typed, counts only
// in the error); chars distribute one per box in DOM order.
func enterCodeScript649(selector, origin, code string) string {
	sel, _ := json.Marshal(selector)
	org, _ := json.Marshal(origin)
	val, _ := json.Marshal(code)
	return `/*orion-enter-code649*/ (() => {
  const selector = ` + string(sel) + `, expectOrigin = ` + string(org) + `, value = ` + string(val) + `;
  if (location.origin !== expectOrigin) return JSON.stringify({ok:false,error:"tab origin moved"});
  const els = [...document.querySelectorAll(selector)];
  if (!els.length) return JSON.stringify({ok:false,error:"selector matched 0 elements"});
  const hintOf = el => [el.getAttribute("autocomplete")||"", el.getAttribute("name")||"", el.getAttribute("id")||"",
    el.getAttribute("aria-label")||"", el.getAttribute("placeholder")||"", el.getAttribute("inputmode")||""].join(" ").toLowerCase();
  const badHint = /password|passwd|passcode|card|cc-|credit|cvv|cvc|e-?mail|username|user-name|ssn|secret|token/;
  const codeHint = /one[- ]?time|otp|verification|auth[- ]?code|login[- ]?code|security[- ]?code|\bcode\b/;
  const evidence = el => /(^|\s)one-time-code(\s|$)/.test(el.getAttribute("autocomplete")||"") || codeHint.test(hintOf(el));
  const typeOf = el => (el.getAttribute("type") || "text").toLowerCase();
  const singleChar = el => el.maxLength === 1 || el.getAttribute("maxlength") === "1";
  const usableBox = el => (el.tagName||"").toLowerCase() === "input" &&
    ["text","tel","number",""].includes(typeOf(el)) && singleChar(el) && !el.disabled && !el.readOnly;
  const formGuard = el => {
    const form = el.form || (el.closest && el.closest("form"));
    return !(form && form.querySelector('input[type="password" i], input[autocomplete="cc-number" i], input[autocomplete="current-password" i], input[autocomplete="new-password" i]'));
  };
  const setValue = (el, v) => {
    const proto = (el.tagName||"").toLowerCase() === "textarea" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, "value");
    if (setter && setter.set) setter.set.call(el, v); else el.value = v;
    el.dispatchEvent(new Event("input", {bubbles:true}));
    el.dispatchEvent(new Event("change", {bubbles:true}));
  };
  let boxes = null;
  if (els.length > 1) boxes = els;
  else if (usableBox(els[0])) {
    let scope = els[0].parentElement;
    for (let d = 0; scope && d < 5; d++, scope = scope.parentElement) {
      const cand = [...scope.querySelectorAll("input")].filter(usableBox);
      if (cand.includes(els[0]) && cand.length >= 2) {
        // r664: stop at the FIRST multi-box scope — climbing
        // on while cand < code length filled across sibling
        // groups; a count mismatch refuses, nothing typed.
        boxes = cand;
        break;
      }
      if ((scope.tagName||"").toLowerCase() === "form") break;
    }
    if (!boxes) boxes = els;
  }
  if (boxes) {
    if (boxes.length !== value.length)
      return JSON.stringify({ok:false,error:"code boxes " + boxes.length + ", code length " + value.length + "; nothing typed"});
    for (const box of boxes) {
      if (!usableBox(box)) return JSON.stringify({ok:false,error:"code box is not a single-char input, refused"});
      if (badHint.test(hintOf(box)))
        return JSON.stringify({ok:false,error:"code box looks like a credential/payment field, refused"});
      if (!formGuard(box))
        return JSON.stringify({ok:false,error:"form contains a password/payment field, refused"});
    }
    let containerEvidence = false;
    for (let n = boxes[0].parentElement, d = 0; n && d < 3; d++, n = n.parentElement) {
      if (codeHint.test([n.id||"", n.className||"", n.getAttribute && n.getAttribute("aria-label")||""].join(" ").toLowerCase())) containerEvidence = true;
    }
    if (!boxes.some(evidence) && !containerEvidence)
      return JSON.stringify({ok:false,error:"code boxes have no one-time-code evidence, refused"});
    boxes[0].focus();
    boxes.forEach((box, i) => { setValue(box, value[i]); });
    // r664: recount after ALL fills — a page handler clearing
    // earlier boxes on the last input must not read held==len.
    const held = boxes.reduce((n, box) => n + (box.value||"").length, 0);
    return JSON.stringify({ok:true, tag:"input", held:held, boxes:boxes.length});
  }
  const el = els[0];
  const tag = (el.tagName || "").toLowerCase();
  if (tag !== "input" && tag !== "textarea") return JSON.stringify({ok:false,error:"target is not an input"});
  const type = typeOf(el);
  if (type === "password" || type === "email" || type === "hidden" || type === "file") return JSON.stringify({ok:false,error:"target field type refused"});
  if (badHint.test(hintOf(el)))
    return JSON.stringify({ok:false,error:"target looks like a credential/payment field, refused"});
  if (!evidence(el)) return JSON.stringify({ok:false,error:"target has no one-time-code evidence, refused"});
  if (!formGuard(el))
    return JSON.stringify({ok:false,error:"form contains a password/payment field, refused"});
  el.focus();
  setValue(el, value);
  return JSON.stringify({ok:true, tag:tag, held:(el.value||"").length, boxes:1});
})()`
}

// SecretQuestionAskFunc is QuestionAskFunc for secret answers
// (one-time codes): the transport must not echo the answer in
// the answered-edit or anywhere else. Same signature; the
// distinction is the install seam, so a plain asker can never
// be substituted silently.
type SecretQuestionAskFunc func(ctx context.Context, chatID, senderID int64, question string, options []string, timeout time.Duration) (answer, source string, optionIndex int, err error)

// InstallSecretQuestionAsker installs the secret-question
// transport (framework/wire, after the gateway exists). Nil is
// a no-op. Without it enter_code fails closed — the plain
// question transport echoes answers and must never carry a code.
func (t *browserTool) InstallSecretQuestionAsker(fn SecretQuestionAskFunc) {
	if t == nil || fn == nil {
		return
	}
	t.secretAsk649 = fn
}

// executeEnterCode649 is the thin session wiring. Its own
// bounded context (ask TTL + action room) replaces the 30s
// session timeout, which cannot hold an owner fetching a code.
func (t *browserTool) executeEnterCode649(ctx context.Context, a browserargs.Args) (ToolResult, error) {
	if !t.deps.SessionEnabled {
		return ToolResult{}, t.sessionError("execution",
			"browser session control is not enabled: set \"browser\": {\"session\": {\"enabled\": true}} in ~/.orion/config.json and start Firefox with --remote-debugging-port 9222 (BiDi)")
	}
	if t.secretAsk649 == nil {
		return ToolResult{}, t.sessionError("execution",
			"enter_code is not available here: no secret question transport is configured (it needs a Telegram chat)")
	}
	chatID, senderID, ok := permissions.ApprovalContextFrom(ctx)
	if !ok || chatID == 0 {
		return ToolResult{}, t.sessionError("execution",
			"enter_code needs a Telegram chat: this run has no chat in its context")
	}
	if permissions.IsDiscordSessionID(chatID) {
		return ToolResult{}, t.sessionError("execution",
			"enter_code is not available from Discord yet: question cards are Telegram-only")
	}
	bidiPort := t.deps.BiDiPort
	if bidiPort == 0 {
		bidiPort = defaultBiDiPort
	}
	if bidiPort < 1 || bidiPort > 65535 {
		return ToolResult{}, t.sessionError("execution", "browser session port %d in config is out of range", bidiPort)
	}
	nowFn := t.now
	if nowFn == nil {
		nowFn = time.Now
	}
	h, err := beginCodeHandoff649(chatID, a.ExpectOrigin, a.Selector, nowFn())
	if err != nil {
		return ToolResult{}, t.sessionError("denied", "%v", err)
	}
	if err := t.acquireSessionLease(chatID); err != nil {
		return ToolResult{}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, codeHandoffTTL649+time.Minute)
	defer cancel()
	// Intercept like type: the fill can auto-submit and cause
	// requests, so the request guard must be armed.
	conn, fallback, err := t.connectSession(runCtx, a, bidiPort, true)
	if err != nil {
		return ToolResult{}, err
	}
	if fallback != "" {
		return ToolResult{Text: fallback}, nil
	}
	defer conn.close()
	verifyOrigin := func(vctx context.Context) error {
		loc, err := conn.currentURL(vctx)
		if err != nil {
			return t.sessionError("execution", "read current page URL via %s failed; snapshot again", conn.engine())
		}
		origin, err := browserargs.OriginOf(loc)
		if err != nil || origin != a.ExpectOrigin {
			return t.sessionError("denied",
				"enter_code refused: the Firefox tab is no longer on the approved origin %s (it moved since snapshot); snapshot again and approve the new origin", a.ExpectOrigin)
		}
		if err := t.checkReadablePage(vctx, loc); err != nil {
			return t.sessionError("denied",
				"enter_code refused: the page on the approved origin %s is not a readable public page; snapshot again after navigating to a public page", a.ExpectOrigin)
		}
		return nil
	}
	ask := func(actx context.Context) (string, error) {
		question := fmt.Sprintf("🔐 %s is asking for a one-time login code. Reply with the code from your email/SMS and I will type it into the page once — it stays hidden from the model and history. Reply \"cancel\" / \"বাতিল\" to decline.", a.ExpectOrigin)
		answer, _, _, err := t.secretAsk649(actx, chatID, senderID, question, nil, codeHandoffTTL649)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return "", t.sessionError("timeout", "no code from owner within %s; nothing typed", codeHandoffTTL649)
			}
			return "", t.sessionError("execution", "asking owner for the code failed; nothing typed")
		}
		return answer, nil
	}
	boxesFilled := 1
	typeCode := func(tctx context.Context, code string) (string, error) {
		raw, err := conn.evaluate(tctx, enterCodeScript649(a.Selector, a.ExpectOrigin, code))
		if err != nil {
			return "", t.sessionError("execution", "enter_code via %s failed; snapshot again to see the page state", conn.engine())
		}
		var res struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
			Tag   string `json:"tag"`
			Held  int    `json:"held"`
			Boxes int    `json:"boxes"`
		}
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return "", t.sessionError("execution", "enter_code: undecodable page reply; snapshot again")
		}
		if !res.OK {
			return "", t.sessionError("denied", "enter_code refused: %s", sanitizeSessionField(res.Error, 300))
		}
		if res.Held != len(code) {
			return "", t.sessionError("execution",
				"enter_code: field held %d chars, want %d; snapshot again", res.Held, len(code))
		}
		if res.Boxes > 1 {
			boxesFilled = res.Boxes
		}
		return res.Tag, nil
	}
	tag, err := runCodeHandoff649(runCtx, h, ask, verifyOrigin, typeCode, nowFn)
	if err != nil {
		return ToolResult{}, err
	}
	if a.WaitMs > 0 {
		select {
		case <-time.After(time.Duration(a.WaitMs) * time.Millisecond):
		case <-runCtx.Done():
		}
	}
	boxesNote := ""
	if boxesFilled > 1 {
		boxesNote = fmt.Sprintf(" across %d code boxes", boxesFilled)
	}
	landed, lerr := t.browserPostActionLanding301(runCtx, conn, "enter_code")
	if lerr != nil {
		return ToolResult{}, lerr
	}
	snap, _, serr := t.leanSessionSnapshot653(runCtx, conn, a)
	if serr != nil {
		// The code WAS typed; a snapshot failure must not read
		// as "nothing happened" (the owner would re-approve and
		// burn a second code).
		return ToolResult{Text: fmt.Sprintf("Browser session (%s): owner code typed into <%s> %s%s on %s (code hidden).%s Snapshot failed (%v) — snapshot again to verify the logged-in state; do not re-enter the code.",
			conn.engine(), sanitizeSessionField(tag, 32), sanitizeSessionField(a.Selector, 512), boxesNote, a.ExpectOrigin, landed, serr)}, nil
	}
	return ToolResult{Text: fmt.Sprintf("Browser session (%s): owner code typed into <%s> %s%s on %s (code hidden).%s Click the verify/continue button if the page did not advance, then snapshot to verify the logged-in state.\n%s",
		conn.engine(), sanitizeSessionField(tag, 32), sanitizeSessionField(a.Selector, 512), boxesNote, a.ExpectOrigin, landed+browserDialogEvidence319(conn), snap)}, nil
}
