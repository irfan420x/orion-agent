package tools

// r297 lane B: snapshot-bound element identity for browser DOM
// click/type (Lyra takeaway 3, Hermes stale-refusal mechanism;
// desktop ground/input already binds snapshot_id+element_id).
//
// Root cause: snapshot returns CSS selectors, click/type bound
// only to expect_origin. Same-origin mutation between snapshot
// and action (SPA re-render, list reorder) makes the same
// selector resolve to a different control and the action lands
// on it; origin binding cannot see that, and the result prose
// names the element actually hit only after the fact.
//
// Shape: sessionSnapshot registers the shown elements'
// identity (tag/role/type/text/label/href — snapshot-disclosed
// fields only, never field values) per chat on the tool
// instance, replacing the previous snapshot so superseded
// handles die. Click/type by selector on the snapshotted
// origin: selector absent from the latest snapshot is a
// structured stale refusal in Go (no page script runs);
// selector present embeds the expected identity in the action
// script and validate() — re-run after scrollIntoView, same JS
// turn as the action — re-extracts identity mirroring the
// snapshot script and refuses stale before acting.
//
// Innocent paths unchanged: no snapshot for this chat/origin
// (legacy selector), click-by-text (text is the identity,
// unique-match enforced in-page), scroll, navigate, snapshot
// output, and unbound script text are byte-identical.
//
// Fail-closed residuals, by design: dynamic text/label
// (counter/timer) refuses stale and re-snapshot is the cheap
// recovery; snapshot-redacted text/href compares against the
// raw click-time value and refuses stale, never clicks wrong;
// two truly identical unlabeled same-tag/type fields have equal
// identity and remain indistinguishable.

import "encoding/json"

// maxBrowserSnapshotChats297 bounds the per-chat binding
// registry over a long daemon life; oldest chat evicted first
// (its next click/type falls back to the legacy unbound path).
const maxBrowserSnapshotChats297 = 64

// browserElementIdentity297 is one snapshotted element's
// identity. JSON field order is the in-page guard's compare
// set; values are exactly what the snapshot script returned.
type browserElementIdentity297 struct {
	Tag   string `json:"tag"`
	Role  string `json:"role"`
	Type  string `json:"type"`
	Text  string `json:"text"`
	Label string `json:"label"`
	Href  string `json:"href"`
}

// browserSnapshotBinding297 is one chat's latest snapshot:
// the origin it was taken on and selector -> identity for the
// elements it showed.
type browserSnapshotBinding297 struct {
	// Firefox BiDi context ID, not a URL/title or DOM selector.
	contextID string
	origin    string
	elements  map[string]browserElementIdentity297
}

// capBrowserIdentityField297 byte-caps one identity field from
// a page reply. Caps sit well above the snapshot script's own
// slices, so a legit value never truncates; a hostile reply
// cannot grow the registry without bound. Truncation can only
// cause a fail-closed stale refusal, never a wrong match.
func capBrowserIdentityField297(s string, max int) string {
	if len(s) > max {
		return s[:max]
	}
	return s
}

// registerBrowserSnapshot297 records snap as chatID's latest
// snapshot, superseding any previous one. Only the elements
// the snapshot output showed (first maxSnapshotElements, with
// a selector) are bound; duplicate selectors keep the first
// identity, matching querySelector first-match semantics.
func (t *browserTool) registerBrowserSnapshot297(chatID int64, origin string, snap sessionSnapshot) {
	t.registerBrowserSnapshotCapped420(chatID, origin, "", snap, maxSnapshotElements)
}

// registerBrowserSnapshotCapped420 binds only the first
// elementCap elements — exactly the ones the capped snapshot
// output showed (r420).
func (t *browserTool) registerBrowserSnapshotCapped420(chatID int64, origin, contextID string, snap sessionSnapshot, elementCap int) {
	elements := make(map[string]browserElementIdentity297)
	for i, el := range snap.Elements {
		if i >= elementCap {
			break
		}
		selector := capBrowserIdentityField297(el.Selector, 2048)
		if selector == "" {
			continue
		}
		if _, dup := elements[selector]; dup {
			continue
		}
		elements[selector] = browserElementIdentity297{
			Tag:   capBrowserIdentityField297(el.Tag, 64),
			Role:  capBrowserIdentityField297(el.Role, 128),
			Type:  capBrowserIdentityField297(el.Type, 128),
			Text:  capBrowserIdentityField297(el.Text, 1024),
			Label: capBrowserIdentityField297(el.Label, 1024),
			Href:  capBrowserIdentityField297(el.Href, 8192),
		}
	}
	t.snap297Mu.Lock()
	defer t.snap297Mu.Unlock()
	if t.snap297ByChat == nil {
		t.snap297ByChat = make(map[int64]*browserSnapshotBinding297)
	}
	if _, known := t.snap297ByChat[chatID]; !known {
		t.snap297Order = append(t.snap297Order, chatID)
		for len(t.snap297Order) > maxBrowserSnapshotChats297 {
			delete(t.snap297ByChat, t.snap297Order[0])
			t.snap297Order = t.snap297Order[1:]
		}
	}
	t.snap297ByChat[chatID] = &browserSnapshotBinding297{origin: origin, contextID: contextID, elements: elements}
}

// browserSnapshotContextChanged returns true if evidence for this origin
// belongs to a different tab. An absent current ID cannot validate a
// previously bound context. The legacy no-snapshot path is unchanged.
func (t *browserTool) browserSnapshotContextChanged(chatID int64, origin, contextID string) bool {
	t.snap297Mu.Lock()
	defer t.snap297Mu.Unlock()
	binding := t.snap297ByChat[chatID]
	return binding != nil && binding.origin == origin && binding.contextID != "" && binding.contextID != contextID
}

// lookupBrowserSnapshot297 resolves selector against chatID's
// latest snapshot. bound=false, stale=false is the legacy
// unbound path (no snapshot for this chat, or the snapshot was
// of a different origin than the approved one). stale=true
// means a snapshot of the approved origin exists and the
// selector was not in it: superseded or unseen, refuse.
func (t *browserTool) lookupBrowserSnapshot297(chatID int64, origin, selector string) (identity browserElementIdentity297, bound, stale bool) {
	t.snap297Mu.Lock()
	defer t.snap297Mu.Unlock()
	binding := t.snap297ByChat[chatID]
	if binding == nil || binding.origin != origin {
		return browserElementIdentity297{}, false, false
	}
	identity, ok := binding.elements[selector]
	if !ok {
		return browserElementIdentity297{}, false, true
	}
	return identity, true, false
}

// browserStaleGuardScript297 is the in-page identity check,
// inserted into bound click/type scripts only. Extraction
// mirrors browserSnapshotScript field for field (editable text
// excluded, label via aria-label -> label[for] ->
// placeholder/name, same slices) minus redaction: a redacted
// snapshot value therefore mismatches and refuses stale,
// fail-closed. Self-contained between the markers so tests can
// execute it in node (originGuard precedent).
const browserStaleGuardScript297 = `/*stale297-start*/
  const stale297 = (el, expected) => {
    const editable = el.isContentEditable || el.tagName === "INPUT" ||
      el.tagName === "TEXTAREA" || el.tagName === "SELECT";
    const esc297 = id => (window.CSS && CSS.escape ? CSS.escape(id) : id);
    const label297 = () => {
      const aria = el.getAttribute && el.getAttribute("aria-label");
      if (aria) return aria.trim().slice(0, 120);
      if (el.id) {
        const l = document.querySelector("label[for=" + esc297(el.id) + "]");
        if (l) return (l.innerText || "").trim().slice(0, 120);
      }
      return String(el.getAttribute &&
        (el.getAttribute("placeholder") || el.getAttribute("name") || "")).slice(0, 120);
    };
    const actual = {
      tag: el.tagName.toLowerCase(),
      role: String((el.getAttribute && el.getAttribute("role")) || "").slice(0, 64),
      type: String((el.getAttribute && el.getAttribute("type") || "")).toLowerCase().slice(0, 64),
      text: editable ? "" : (el.innerText || el.textContent || "")
        .trim().replace(/\s+/g, " ").slice(0, 120),
      label: label297(),
      href: (el.href && /^https?:/i.test(el.href)) ? String(el.href).slice(0, 2048) : ""
    };
    for (const k of ["tag", "role", "type", "text", "label", "href"]) {
      if (actual[k] !== expected[k])
        return "stale element: selector now resolves to a different element than the latest snapshot (identity changed since snapshot); snapshot again";
    }
    return "";
  };
  /*stale297-end*/
`

// stale297GuardDef is the guard definition for a bound script,
// "" when unbound so the script stays byte-identical.
func stale297GuardDef(identity *browserElementIdentity297) string {
	if identity == nil {
		return ""
	}
	return browserStaleGuardScript297
}

// stale297Check is the validate() leg for a bound script, ""
// when unbound. The expected identity enters as a JSON literal
// (json.Marshal), never raw concatenation.
func stale297Check(identity *browserElementIdentity297) string {
	if identity == nil {
		return ""
	}
	b, _ := json.Marshal(identity)
	return "    const sErr = stale297(found.el, " + string(b) + ");\n" +
		"    if (sErr) return sErr;\n"
}
