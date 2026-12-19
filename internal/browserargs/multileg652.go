package browserargs

// r652 browser gap #3: multi-leg account navigation in ONE call
// (benchmark 4df03ca7: Account -> Subscription -> Cancel). The
// only chain before was r379b navigate+type+one click, so
// click->click->click on one origin cost a model step plus a
// snapshot step per leg. Pure platform-independent core
// (Windows-ready): leg decode+validate here, executor wiring in
// tools/browser_multileg652.go.
//
// Approval binds ONE origin: every leg runs on expect_origin,
// navigate legs must stay on it (cross-origin refused at parse,
// so card, grant and executor can never disagree), click targets
// capped so the card shows every leg whole.
//
// r682 chainverify682: an assert_text leg may END the chain (last
// position only, exactly one) — the deterministic verify650
// verdict rides the chain result instead of costing a separate
// verify call + snapshot step after the mutating legs.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const (
	MinChainLegs652   = 2
	MaxChainLegs652   = 6
	MaxChainTarget652 = 128 // click leg target bytes (card shows all legs)
	MaxChainNavURL652 = 1024
)

// ChainStep652 is one validated leg: exactly one kind.
type ChainStep652 struct {
	Kind   string // click_text|click_selector|navigate_url|assert_text
	Target string
}

// parseChainSteps652 strictly decodes the steps array: 2-6 leg
// objects, each exactly one known key with a string value, no
// duplicates/null/unknown/trailing data — same strictness as
// the top-level parser, so gate and tool read identical legs.
func parseChainSteps652(raw json.RawMessage, expectOrigin string) ([]ChainStep652, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return nil, fmt.Errorf("chain steps must be an array of leg objects")
	}
	var steps []ChainStep652
	for dec.More() {
		leg, err := parseChainLeg652(dec, expectOrigin)
		if err != nil {
			return nil, err
		}
		steps = append(steps, leg)
		if len(steps) > MaxChainLegs652 {
			return nil, fmt.Errorf("chain steps must have %d-%d legs", MinChainLegs652, MaxChainLegs652)
		}
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("chain steps do not parse")
	}
	if tok, err := dec.Token(); err != io.EOF {
		_ = tok
		return nil, fmt.Errorf("chain steps have trailing data")
	}
	if len(steps) < MinChainLegs652 {
		return nil, fmt.Errorf("chain steps must have %d-%d legs (one leg is a plain click/navigate)", MinChainLegs652, MaxChainLegs652)
	}
	// r682: assert_text only as the final leg (a mid-chain or
	// repeated verify would assert a state later legs change).
	for i, leg := range steps {
		if leg.Kind == "assert_text" && i != len(steps)-1 {
			return nil, fmt.Errorf("chain assert_text must be the last leg (it asserts the end state)")
		}
	}
	return steps, nil
}

func parseChainLeg652(dec *json.Decoder, expectOrigin string) (ChainStep652, error) {
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return ChainStep652{}, fmt.Errorf("each chain step must be an object with exactly one of click_text, click_selector, navigate_url")
	}
	var leg ChainStep652
	seen := map[string]bool{}
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return ChainStep652{}, fmt.Errorf("chain step does not parse")
		}
		key, ok := ktok.(string)
		if !ok || (key != "click_text" && key != "click_selector" && key != "navigate_url" && key != "assert_text") {
			return ChainStep652{}, fmt.Errorf("unknown chain step field (use exactly one of click_text, click_selector, navigate_url, assert_text)")
		}
		if seen[key] {
			return ChainStep652{}, fmt.Errorf("duplicate chain step field %q", key)
		}
		seen[key] = true
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return ChainStep652{}, fmt.Errorf("chain step %q does not parse", key)
		}
		if string(val) == "null" {
			return ChainStep652{}, fmt.Errorf("chain step %q must not be null", key)
		}
		var s string
		if err := json.Unmarshal(val, &s); err != nil {
			return ChainStep652{}, fmt.Errorf("chain step %q must be a string", key)
		}
		leg = ChainStep652{Kind: key, Target: s}
	}
	if _, err := dec.Token(); err != nil {
		return ChainStep652{}, fmt.Errorf("chain step does not parse")
	}
	if len(seen) != 1 {
		return ChainStep652{}, fmt.Errorf("each chain step needs exactly one of click_text, click_selector, navigate_url, assert_text")
	}
	if leg.Kind == "navigate_url" {
		leg.Target = strings.TrimSpace(leg.Target)
		if len(leg.Target) > MaxChainNavURL652 {
			return ChainStep652{}, fmt.Errorf("chain navigate_url is over the %d-byte cap", MaxChainNavURL652)
		}
		if err := validateURL("navigate", leg.Target); err != nil {
			return ChainStep652{}, err
		}
		origin, err := OriginOf(leg.Target)
		if err != nil || origin != expectOrigin {
			return ChainStep652{}, fmt.Errorf("chain navigate_url must stay on the approved origin %s (cross-origin legs need their own approval)", expectOrigin)
		}
		return leg, nil
	}
	if leg.Kind == "assert_text" {
		leg.Target = strings.TrimSpace(leg.Target)
	}
	if leg.Target == "" || len(leg.Target) > MaxChainTarget652 {
		return ChainStep652{}, fmt.Errorf("chain %s target must be 1-%d bytes", leg.Kind, MaxChainTarget652)
	}
	if hasControl(leg.Target) || hasAmbiguousFormat(leg.Target) {
		return ChainStep652{}, fmt.Errorf("chain target contains control/format characters the approval card cannot show unambiguously")
	}
	return leg, nil
}
