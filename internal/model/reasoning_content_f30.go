package model

import (
	"net/url"
	"strings"
)

// F30 — reasoning_content same-turn round-trip.
//
// DeepSeek's thinking mode returns reasoning_content alongside an
// assistant tool-call message and requires that exact field back
// on the next request of the same turn; omitting it rejects the
// request. The field is provider-private: it must not enter
// persistent history, transcripts or logs, must not be sent to a
// different provider (a failover leg of the same step included),
// and must not survive into the next turn. The contract:
//
//   - Message.ReasoningContent (+Present for an explicit "")
//     carries it in memory only, json:"-" (types.go).
//   - The agent appends the ephemeral copy to the in-flight
//     messages and records a stripped copy (WithoutReasoningContent).
//   - Only an adapter that requires the echo puts it on the wire
//     (echoesReasoningContent); every other adapter's conversion
//     ignores the field by construction.

// WithoutReasoningContent returns m with the transient reasoning
// field removed: the copy that may be recorded, logged, handed to
// another provider, or carried into a later turn.
func (m Message) WithoutReasoningContent() Message {
	m.ReasoningContent = ""
	m.ReasoningContentPresent = false
	return m
}

// StripReasoningContent returns a copy of msgs with every
// message's transient reasoning field removed. The input slice
// and its messages are never modified.
func StripReasoningContent(msgs []Message) []Message {
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		out[i] = m.WithoutReasoningContent()
	}
	return out
}

// echoesReasoningContent reports whether this OpenAI-compatible
// adapter must echo reasoning_content back on assistant tool-call
// messages. Only the DeepSeek adapter requires it: the provider
// named deepseek, or any OpenAI-compatible config whose endpoint
// IS the DeepSeek API host (a custom/openai entry pointed there
// is the same adapter by endpoint). OpenAI, OpenRouter, or-free
// and custom endpoints elsewhere never receive the field — their
// wire contracts do not define it and a strict upstream can 400
// on the unknown field, which is exactly the failover-leg leak
// F30 forbids.
func (p *openAIProvider) echoesReasoningContent() bool {
	if p.Name() == "deepseek" {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(p.cfg.BaseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.deepseek.com")
}
