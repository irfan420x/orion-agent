package model

import "strings"

// flattenToolHistoryForToolFree renders tool artifacts in history as
// plain text for a request that defines NO tools (r391 lane B).
//
// The tool-free final (core forceFinalStep) strips tool definitions
// to shed catalogue cost and force an answer, but the in-flight
// history still carries assistant tool_calls and role:"tool"
// results. Strict OpenAI-compatible upstreams reject that shape
// with 400 (tool artifacts referencing undefined tools; an explicit
// "tools":[] does not define them either), and freepool/failover
// re-send the identical shape to every fallback leg, so one bad
// shape kills the whole chain (2026-12-18: glm-5.3:free 429,
// fallback 400 on tool-free final, only navigate done).
//
// Flattening keeps the evidence (call name, arguments, result text,
// result images) as ordinary messages the model can answer from,
// with no tool_calls/tool_call_id/tool role on the wire. Callers
// apply it only when the request defines no tools; a history with
// no tool artifacts is returned unchanged (same slice), so
// history-free tool-free calls (compaction side call, r243) and
// every tool-using request stay byte-identical.
//
// r393: the flattened shape must also strictly alternate. Each
// tool result becomes a user turn, so result + final instruction
// (and parallel results) produced consecutive user turns, which
// strict chat templates reject with 400 — the Anthropic seam
// already merges same-role turns for exactly this reason, the
// OpenAI/Ollama seams did not (post-391b scaledown leg still
// 400'd on the tool-free final; exact body UNVERIFIED). Merging
// here covers all three seams at once. Empty user/assistant
// turns are dropped for the same strict-template reason. Images
// keep only the last turn of a merged run (earlier ones become
// the [ছবি] placeholder): a screenshot followed by a text turn
// no longer rides as image_url to a possibly text-only leg,
// while a run ending on the screenshot keeps it.
func flattenToolHistoryForToolFree(msgs []Message) []Message {
	hasArtifacts := false
	for _, m := range msgs {
		if len(m.ToolCalls) > 0 || m.Role == "tool" {
			hasArtifacts = true
			break
		}
	}
	if !hasArtifacts {
		return msgs
	}
	names := map[string]string{}
	for _, m := range msgs {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				names[tc.ID] = tc.Name
			}
		}
	}
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		switch {
		case m.Role == "tool":
			label := "[tool result]"
			if name := names[m.ToolCallID]; name != "" {
				label = "[tool result: " + name + "]"
			}
			content := label
			if strings.TrimSpace(m.Content) != "" {
				content += "\n" + m.Content
			}
			out = appendFlattened393(out, Message{Role: "user", Content: content, Images: m.Images})
		case len(m.ToolCalls) > 0:
			var b strings.Builder
			b.WriteString(m.Content)
			for _, tc := range m.ToolCalls {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString("[called tool " + tc.Name)
				if args := strings.TrimSpace(tc.Arguments); args != "" && args != "{}" {
					b.WriteString(" with arguments " + args)
				}
				b.WriteString("]")
			}
			out = appendFlattened393(out, Message{Role: m.Role, Content: b.String(), Images: m.Images})
		default:
			// F30: a tool-free request has no tool-call
			// message to echo reasoning on; the flattened
			// copy must not carry the private field.
			out = appendFlattened393(out, m.WithoutReasoningContent())
		}
	}
	return out
}

// appendFlattened393 appends one flattened turn, merging it into
// the previous turn when both share a non-system role and
// dropping empty user/assistant turns (r393, see above).
func appendFlattened393(out []Message, m Message) []Message {
	if m.Role != "system" && strings.TrimSpace(m.Content) == "" && len(m.Images) == 0 {
		return out
	}
	if n := len(out); n > 0 && m.Role != "system" && out[n-1].Role == m.Role {
		prev := &out[n-1]
		content := prev.Content
		if len(prev.Images) > 0 {
			// Only the last turn of the run keeps its
			// images; earlier ones degrade to the
			// placeholder so no new image surface is
			// created for a possibly text-only leg.
			if content != "" {
				content += "\n"
			}
			content += imagePlaceholder
			prev.Images = nil
		}
		if m.Content != "" {
			if content != "" {
				content += "\n"
			}
			content += m.Content
		}
		prev.Content = content
		prev.Images = m.Images
		return out
	}
	return append(out, m)
}

// toolFreeMessages returns req.Messages flattened when the request
// defines no tools, unchanged otherwise.
func toolFreeMessages(req ChatRequest) []Message {
	if len(req.Tools) > 0 {
		return req.Messages
	}
	return flattenToolHistoryForToolFree(req.Messages)
}
