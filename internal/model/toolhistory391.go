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
			// Images (screenshots) ride along: they are the
			// evidence the final answer may need.
			out = append(out, Message{Role: "user", Content: content, Images: m.Images})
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
			out = append(out, Message{Role: m.Role, Content: b.String(), Images: m.Images})
		default:
			out = append(out, m)
		}
	}
	return out
}

// toolFreeMessages returns req.Messages flattened when the request
// defines no tools, unchanged otherwise.
func toolFreeMessages(req ChatRequest) []Message {
	if len(req.Tools) > 0 {
		return req.Messages
	}
	return flattenToolHistoryForToolFree(req.Messages)
}
