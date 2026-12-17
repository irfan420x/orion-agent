package tools

// r342: evaluate-result shape validation for both browser legs.
//
// Every script cdpEvaluateIsolated / bidiConn.evaluate runs
// returns a JSON string (extract/snapshot/click/type/scroll) or
// location.href. Neither leg validated the result type: a reply
// with result.type "undefined"/"object" (or, BiDi, a missing or
// unknown top-level type) decoded to value "" with nil error.
// Downstream that masqueraded as a page-content decode failure
// ("decode extracted page: unexpected end of JSON input") or,
// worse, as evidence the tab had moved (currentURL "" fails the
// origin comparison with the generic mismatch refusal). A
// non-string result is a protocol-shape failure and now fails
// closed naming the actual type, like the sibling shape checks
// (getFrameTree no frame, createIsolatedWorld no context,
// addIntercept no id). Innocent string replies — including an
// empty string value — are byte-identical to before. The type
// string is browser-supplied, so it is sanitized/capped before
// it reaches the model.

import (
	"encoding/json"
	"fmt"
)

// decodeCDPEvaluate342 decodes one Runtime.evaluate reply.
func decodeCDPEvaluate342(raw json.RawMessage) (string, error) {
	var eval struct {
		Result struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &eval); err != nil {
		return "", fmt.Errorf("decode CDP evaluate reply: %w", err)
	}
	if eval.ExceptionDetails != nil {
		text := sanitizeSessionField(eval.ExceptionDetails.Text, 300)
		if text == "" {
			text = "page script exception"
			return "", fmt.Errorf("%s", text)
		}
		return "", fmt.Errorf("page script exception: %s", text)
	}
	if eval.Result.Type != "string" {
		return "", fmt.Errorf("CDP evaluate returned no string result (result type %q)",
			sanitizeSessionField(eval.Result.Type, 32))
	}
	return eval.Result.Value, nil
}

// decodeBiDiEvaluate342 decodes one script.evaluate reply.
func decodeBiDiEvaluate342(raw json.RawMessage) (string, error) {
	var res struct {
		Type   string `json:"type"`
		Result struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("decode BiDi evaluate reply: %w", err)
	}
	if res.Type == "exception" || res.ExceptionDetails != nil {
		text := "page script exception"
		if res.ExceptionDetails != nil && res.ExceptionDetails.Text != "" {
			text = sanitizeSessionField(res.ExceptionDetails.Text, 300)
		}
		return "", fmt.Errorf("%s", text)
	}
	if res.Type != "success" || res.Result.Type != "string" {
		kind := res.Result.Type
		if res.Type != "success" {
			kind = res.Type
		}
		return "", fmt.Errorf("BiDi evaluate returned no string result (result type %q)",
			sanitizeSessionField(kind, 32))
	}
	return res.Result.Value, nil
}
