// Package model — Anthropic provider (Messages API).
package model

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const anthropicVersion = "2023-06-01"

type anthropicProvider struct {
	cfg    ProviderConfig
	client *http.Client
	// pool is the credential pool (P2-4), built by NewProvider.
	// Nil only for hand-built providers in tests; poolForCall
	// then derives an ephemeral pool from cfg.
	pool *credentialPool
}

// poolForCall returns the provider's credential pool, deriving
// an ephemeral one from cfg for a hand-built provider that never
// went through NewProvider.
func (p *anthropicProvider) poolForCall() *credentialPool {
	if p.pool != nil {
		return p.pool
	}
	return newCredentialPool(p.Name(), p.cfg)
}

func (p *anthropicProvider) Name() string { return "anthropic" }

// ModelName reports the model this client is configured for (the
// optional model.ModelNameProvider capability, used by the agent
// to name the serving model after a failover).
func (p *anthropicProvider) ModelName() string { return p.cfg.Model }

// --- wire types ---

// anthropicContentBlock is one block in a message content array, or in a
// response. Fields are used per block type.
type anthropicContentBlock struct {
	Type string `json:"type"` // text | tool_use | tool_result | image
	// text
	Text string `json:"text,omitempty"`
	// tool_use
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	// tool_result: a plain string for text-only results, or an array
	// of content blocks (text + image) when the result carries
	// images — Anthropic accepts both shapes for tool_result
	// content. The field is any for exactly that reason; every
	// other use of this struct keeps it a string.
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   any    `json:"content,omitempty"`
	// image
	Source *anthropicImageSource `json:"source,omitempty"`
	// CacheControl marks a prompt-cache breakpoint (M-H2):
	// Anthropic caching is explicit, so without breakpoints the
	// stable prefix is re-priced in full on every call however
	// byte-stable it is. Set only by buildRequest, on the
	// system block and the last message block.
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

// anthropicCacheControl is the ephemeral (5-minute TTL) cache
// breakpoint marker. The 5-minute default matches conversation
// cadence; the 1-hour TTL costs a 2x write premium and is not
// used (docs/prompt-cache-discipline.md).
type anthropicCacheControl struct {
	Type string `json:"type"` // "ephemeral"
}

func ephemeralBreakpoint() *anthropicCacheControl {
	return &anthropicCacheControl{Type: "ephemeral"}
}

// anthropicImageSource is the base64 payload of an image block.
type anthropicImageSource struct {
	Type      string `json:"type"` // base64
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicMessage struct {
	Role    string `json:"role"` // user | assistant
	Content any    `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
	// CacheControl on the last stable tool caches the whole
	// stable tools prefix (M-H2); revealed tools append after
	// it, so a reveal does not move the breakpoint.
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicRequest struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	// System is a []anthropicContentBlock carrying the cache
	// breakpoint when a system prompt is present (the string
	// form cannot carry cache_control), omitted when absent.
	System      any                `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	Stream      bool               `json:"stream,omitempty"`
}

// anthropicUsage is the usage object of a Messages response (or
// a stream message_start/message_delta event). Anthropic splits
// the prompt three ways: input_tokens is ONLY the uncached part;
// cache_read_input_tokens were served from cache and
// cache_creation_input_tokens were written to it (billed at a
// write premium, priced here at the plain input rate — counted,
// not hidden, but not at the premium). The prompt total is the
// SUM of the three (E): treating input_tokens as the total made
// a mostly-cached prompt report prompt < cached, and the hit
// clamped away. Cache fields are pointers so "provider did not
// report" (nil) stays distinct from "reported zero".
type anthropicUsage struct {
	InputTokens              int  `json:"input_tokens"`
	OutputTokens             int  `json:"output_tokens"`
	CacheReadInputTokens     *int `json:"cache_read_input_tokens,omitempty"`
	CacheCreationInputTokens *int `json:"cache_creation_input_tokens,omitempty"`
	// raw is the verbatim usage object, for the
	// ORION_DEBUG_USAGE raw-usage log (E).
	raw json.RawMessage
}

// UnmarshalJSON captures the verbatim usage object before the
// typed decode (see openAIUsage).
func (u *anthropicUsage) UnmarshalJSON(data []byte) error {
	type alias anthropicUsage
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*u = anthropicUsage(a)
	u.raw = append(json.RawMessage(nil), data...)
	return nil
}

// promptTokens is the full prompt size: uncached input + cache
// reads + cache writes, each clamped at zero so a malformed
// negative field cannot shrink the total.
func (u anthropicUsage) promptTokens() int {
	total := 0
	for _, n := range []int{u.InputTokens, ptrOrZero(u.CacheReadInputTokens), ptrOrZero(u.CacheCreationInputTokens)} {
		if n > 0 {
			total += n
		}
	}
	return total
}

// ptrOrZero dereferences a usage pointer, 0 when absent.
func ptrOrZero(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

type anthropicResponse struct {
	Model   string `json:"model"`
	Content []struct {
		Type  string          `json:"type"`
		Text  string          `json:"text,omitempty"`
		ID    string          `json:"id,omitempty"`
		Name  string          `json:"name,omitempty"`
		Input json.RawMessage `json:"input,omitempty"`
	} `json:"content"`
	StopReason string             `json:"stop_reason"`
	Usage      anthropicUsage     `json:"usage"`
	Error      *anthropicAPIError `json:"error,omitempty"`
}

// anthropicAPIError is one provider error object. Message may be
// empty; describe() falls back to the type so an empty message can
// never make an error object look like success (Audit 3 stress).
type anthropicAPIError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message"`
}

func (e *anthropicAPIError) describe() string {
	if e == nil {
		return "unspecified error"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Type != "" {
		return e.Type
	}
	return "unspecified error"
}

// --- conversion ---

// toAnthropicMessages extracts the FIRST system message to a
// top-level string and converts the remaining turns, turning tool
// results into tool_result blocks and assistant tool calls into
// tool_use blocks.
//
// Only the first system message is extracted (M-H2, fix round
// 1): it is the stable prompt (identity, rules, personality,
// skill catalogue). Every later system message is volatile by
// construction — the agent loop's recall/typed-memory sections,
// placed after the history precisely because they change every
// turn — and hoisting one into the top-level system prompt
// would put that churn at the very front of the wire prefix,
// invalidating the cached tools+system+history on every turn.
// "Leading" is not a safe test for that: on a first turn the
// history is empty, and a budget trim can drop every history
// turn, so recall becomes leading-adjacent in both shapes.
// Position in the system sequence is the invariant instead:
// first extracts, the rest ride in position as user text
// blocks — after the stable prefix, before the question they
// inform. A whitespace-only first system message extracts to
// nothing (no system block, no breakpoint) and does not promote
// the next system message into its place.
//
// Consecutive tool messages are merged into a single user turn carrying
// one tool_result block per result: Anthropic requires strictly
// alternating user/assistant turns, so emitting one user turn per tool
// result would produce consecutive user turns and an HTTP 400 on the
// next Chat whenever a turn called two or more tools.
//
// Consecutive same-role messages are merged in general, for the same
// reason: the agent loop can append a plain user message (the
// deferred-call reminder) right after a tool_result user turn, and
// memory can hold two adjacent user turns; either would be a 400
// without the merge. Assistant turns merge the same way.
//
// An error is returned when a tool call's arguments are not valid JSON
// (or are an empty string): silently substituting {} would mask a
// malformed turn and send the model a call it never made.
func toAnthropicMessages(msgs []Message) (system string, out []anthropicMessage, err error) {
	seenSystem := false
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		switch m.Role {
		case "system":
			if !seenSystem {
				seenSystem = true
				if strings.TrimSpace(m.Content) != "" {
					system = m.Content
				}
			} else if strings.TrimSpace(m.Content) != "" {
				// Volatile system content (recall): in
				// position, never hoisted (see above).
				out = appendAnthropicMessage(out, anthropicMessage{
					Role:    "user",
					Content: []anthropicContentBlock{{Type: "text", Text: m.Content}},
				})
			}
		case "tool":
			blocks := []anthropicContentBlock{}
			for i < len(msgs) && msgs[i].Role == "tool" {
				blocks = append(blocks, anthropicContentBlock{
					Type:      "tool_result",
					ToolUseID: msgs[i].ToolCallID,
					Content:   anthropicToolResultContent(msgs[i]),
				})
				i++
			}
			i-- // outer loop's i++ moves to the first non-tool message
			out = appendAnthropicMessage(out, anthropicMessage{Role: "user", Content: blocks})
		case "assistant":
			if len(m.ToolCalls) == 0 {
				out = appendAnthropicMessage(out, anthropicMessage{Role: "assistant", Content: m.Content})
				continue
			}
			blocks := make([]anthropicContentBlock, 0, len(m.ToolCalls)+1)
			if m.Content != "" {
				blocks = append(blocks, anthropicContentBlock{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				input := json.RawMessage(`{}`)
				if strings.TrimSpace(tc.Arguments) != "" {
					var raw json.RawMessage
					if jerr := json.Unmarshal([]byte(tc.Arguments), &raw); jerr != nil {
						return "", nil, fmt.Errorf("anthropic: invalid JSON arguments for tool %q: %w", tc.Name, jerr)
					}
					input = raw
				}
				blocks = append(blocks, anthropicContentBlock{
					Type:  "tool_use",
					ID:    tc.ID,
					Name:  tc.Name,
					Input: input,
				})
			}
			out = appendAnthropicMessage(out, anthropicMessage{Role: "assistant", Content: blocks})
		default:
			// "user" is passed through as a user turn. Any unknown role
			// is also mapped to user: Anthropic only accepts
			// user/assistant (plus extracted system), so passing an
			// unknown role verbatim would produce a 400. A user
			// message carrying images becomes content blocks (text
			// + one image block per image) instead of a plain
			// string.
			if len(m.Images) > 0 {
				out = appendAnthropicMessage(out, anthropicMessage{Role: "user", Content: anthropicImageBlocks(m)})
				continue
			}
			out = appendAnthropicMessage(out, anthropicMessage{Role: "user", Content: m.Content})
		}
	}
	return system, out, nil
}

// anthropicToolResultContent renders a tool result for a tool_result
// block: the plain text when there are no images, otherwise content
// blocks — the text first, then one image block per image. Images
// with an unknown media type or empty data are skipped, so a
// malformed image degrades to text instead of producing a 400.
func anthropicToolResultContent(m Message) any {
	if len(m.Images) == 0 {
		return m.Content
	}
	return anthropicImageBlocks(m)
}

// anthropicImageBlocks renders a message as content blocks: the text
// (when non-empty) plus one image block per usable image. Callers
// use it for image-bearing user messages and tool results alike.
func anthropicImageBlocks(m Message) []anthropicContentBlock {
	blocks := []anthropicContentBlock{}
	if strings.TrimSpace(m.Content) != "" {
		blocks = append(blocks, anthropicContentBlock{Type: "text", Text: m.Content})
	}
	for _, img := range m.Images {
		if len(img.Data) == 0 {
			continue
		}
		mediaType := img.MIMEType
		if mediaType != "image/jpeg" && mediaType != "image/png" {
			continue
		}
		blocks = append(blocks, anthropicContentBlock{
			Type: "image",
			Source: &anthropicImageSource{
				Type:      "base64",
				MediaType: mediaType,
				Data:      base64.StdEncoding.EncodeToString(img.Data),
			},
		})
	}
	if len(blocks) == 0 {
		// No text and no usable image: an empty block list would
		// be a 400, so fall back to the plain text (possibly
		// empty, which the caller already accepted for text
		// messages).
		return []anthropicContentBlock{{Type: "text", Text: m.Content}}
	}
	return blocks
}

// appendAnthropicMessage appends a turn, merging it into the previous
// turn when both have the same role, so the converted conversation
// always strictly alternates user/assistant as Anthropic requires.
func appendAnthropicMessage(out []anthropicMessage, m anthropicMessage) []anthropicMessage {
	if n := len(out); n > 0 && out[n-1].Role == m.Role {
		out[n-1].Content = mergeAnthropicContent(out[n-1].Content, m.Content)
		return out
	}
	return append(out, m)
}

// mergeAnthropicContent concatenates the content of two same-role
// turns. String + string joins with a newline; block content gains
// the other's text as a text block (a tool_result turn followed by a
// plain reminder becomes one user turn with a tool_result block and
// a text block). Content here is only ever a string or a
// []anthropicContentBlock.
func mergeAnthropicContent(a, b any) any {
	aStr, aIsStr := a.(string)
	bStr, bIsStr := b.(string)
	switch {
	case aIsStr && bIsStr:
		if aStr == "" {
			return bStr
		}
		if bStr == "" {
			return aStr
		}
		return aStr + "\n" + bStr
	case aIsStr:
		blocks := []anthropicContentBlock{}
		if aStr != "" {
			blocks = append(blocks, anthropicContentBlock{Type: "text", Text: aStr})
		}
		return append(blocks, b.([]anthropicContentBlock)...)
	default:
		blocks := a.([]anthropicContentBlock)
		if bIsStr {
			if bStr == "" {
				return blocks
			}
			return append(blocks, anthropicContentBlock{Type: "text", Text: bStr})
		}
		return append(blocks, b.([]anthropicContentBlock)...)
	}
}

// toAnthropicTools converts the definitions and marks the
// tools cache breakpoint (M-H2) on the last STABLE tool:
// stable is ChatRequest.StableTools (the core count); revealed
// tools append after it, so a mid-session reveal changes the
// tail without moving the breakpoint or invalidating the cached
// core prefix. The count's semantics (fix round 1, F3):
// negative means unspecified — the whole list is treated as
// stable, breakpoint on the last tool; zero means NO tool is
// stable (a skill filter kept only revealed tools) — no tools
// breakpoint at all, never one on a volatile tail tool; beyond
// the list clamps to the last tool.
func toAnthropicTools(tools []ToolDefinition, stable int) []anthropicTool {
	if len(tools) == 0 {
		return nil
	}
	if stable < 0 || stable > len(tools) {
		stable = len(tools)
	}
	out := make([]anthropicTool, 0, len(tools))
	for i, t := range tools {
		schema := t.Parameters
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tool := anthropicTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: schema,
		}
		if i == stable-1 {
			tool.CacheControl = ephemeralBreakpoint()
		}
		out = append(out, tool)
	}
	return out
}

// lastMessageIsMultiStep reports whether the request already
// carries a tool result in its last message — the turn has
// executed at least one tool step, so a further step re-reading
// this prefix is likely. A merged reminder after the tool
// result still counts: the tool_result block is in the same
// final user turn.
func lastMessageIsMultiStep(messages []anthropicMessage) bool {
	if len(messages) == 0 {
		return false
	}
	blocks, ok := messages[len(messages)-1].Content.([]anthropicContentBlock)
	if !ok {
		return false
	}
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return true
		}
	}
	return false
}

// markLastMessageBreakpoint puts the messages cache breakpoint
// (M-H2) on the last content-bearing block of the last
// message: within a multi-step turn the conversation only
// grows by appending, so the next step's prefix up to this
// point is byte-identical and can be served from cache instead
// of re-pricing the whole history + tool results. Callers gate
// it on lastMessageIsMultiStep (fix round 1, F2): on an
// initial user turn the mark would pay the 1.25x cache-write
// premium on the history+recall+question delta and a
// single-step turn — the common case — never re-reads it.
//
// Empty shapes never carry the mark (F4): empty/whitespace text
// blocks and empty tool results are skipped, walking back to
// the last block with actual content; if none has content,
// nothing is marked. A plain-string last message becomes a
// one-block array (the string form cannot carry cache_control).
func markLastMessageBreakpoint(messages []anthropicMessage) {
	if len(messages) == 0 {
		return
	}
	last := &messages[len(messages)-1]
	switch content := last.Content.(type) {
	case string:
		if strings.TrimSpace(content) == "" {
			return
		}
		last.Content = []anthropicContentBlock{{
			Type:         "text",
			Text:         content,
			CacheControl: ephemeralBreakpoint(),
		}}
	case []anthropicContentBlock:
		for i := len(content) - 1; i >= 0; i-- {
			if anthropicBlockHasContent(content[i]) {
				content[i].CacheControl = ephemeralBreakpoint()
				last.Content = content
				return
			}
		}
	}
}

// anthropicBlockHasContent reports whether a block carries
// anything worth a cache breakpoint: non-whitespace text, a
// tool result with non-whitespace text or image blocks, a tool
// call, or an image.
func anthropicBlockHasContent(b anthropicContentBlock) bool {
	switch b.Type {
	case "text":
		return strings.TrimSpace(b.Text) != ""
	case "tool_result":
		switch c := b.Content.(type) {
		case string:
			return strings.TrimSpace(c) != ""
		case []anthropicContentBlock:
			for _, sub := range c {
				if anthropicBlockHasContent(sub) {
					return true
				}
			}
			return false
		default:
			return c != nil
		}
	default:
		return true
	}
}

func mapAnthropicStopReason(reason string) string {
	switch reason {
	case "end_turn", "stop_sequence":
		return "stop"
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	default:
		if reason == "" {
			return "stop"
		}
		return reason
	}
}

// headers returns the headers for the pool's sticky key;
// Chat/Stream build per-key headers through headersFor so
// rotation can swap the credential.
func (p *anthropicProvider) headers() map[string]string {
	return p.headersFor(p.poolForCall().currentKey())
}

// headersFor builds the headers for one pool key.
func (p *anthropicProvider) headersFor(key string) map[string]string {
	return map[string]string{
		"Content-Type":      "application/json",
		"x-api-key":         key,
		"anthropic-version": anthropicVersion,
	}
}

func (p *anthropicProvider) buildRequest(req ChatRequest, stream bool) (anthropicRequest, error) {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 1024
	}
	system, messages, err := toAnthropicMessages(toolFreeMessages(req))
	if err != nil {
		return anthropicRequest{}, err
	}
	if len(messages) == 0 {
		// A system prompt alone is not a conversation: Anthropic
		// rejects an empty messages array with a 400, so fail
		// here with a clear error instead of sending it.
		return anthropicRequest{}, errors.New("anthropic: request has no messages (a system prompt alone is not a conversation)")
	}
	// Cache breakpoints (M-H2, up to 3 of Anthropic's 4): last
	// stable tool, system block, last message block. Each sits
	// on the last byte-stable content at its cadence — tools
	// change on reveal, system on personality/skill-catalogue
	// change, messages grow append-only within a turn. The
	// last-message breakpoint fires only once the turn is
	// already multi-step (fix round 1, F2): the request ends
	// with a tool result, so a next step is likely to re-read
	// the prefix. On an initial user turn it would pay the
	// 1.25x write premium on the whole history+recall+question
	// delta, and a single-step turn never re-reads it; tool-less
	// side calls (selector, extraction, compaction) never carry
	// a tool result, so their volatile transcripts stay
	// uncached by the same gate.
	// See docs/prompt-cache-discipline.md.
	if len(req.Tools) > 0 && lastMessageIsMultiStep(messages) {
		markLastMessageBreakpoint(messages)
	}
	r := anthropicRequest{
		Model:     p.cfg.Model,
		MaxTokens: maxTokens,
		Messages:  messages,
		Tools:     toAnthropicTools(req.Tools, req.StableTools),
		Stream:    stream,
	}
	if system != "" {
		r.System = []anthropicContentBlock{{
			Type:         "text",
			Text:         system,
			CacheControl: ephemeralBreakpoint(),
		}}
	}
	if req.Temperature != nil {
		r.Temperature = req.Temperature
	}
	return r, nil
}

// Chat performs one Anthropic Messages API call.
func (p *anthropicProvider) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	built, err := p.buildRequest(req, false)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(built)
	if err != nil {
		return nil, fmt.Errorf("anthropic: encoding request: %w", err)
	}
	url := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/messages"
	status, body, err := doWithRetryPool(ctx, p.client, http.MethodPost, url, p.poolForCall(), p.headersFor, payload, 0)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, apiError("anthropic", status, body)
	}
	var resp anthropicResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("anthropic: decoding response: %w (body: %s)", err, bodyExcerpt(body))
	}
	if resp.Error != nil {
		// Any error object is a failure, even with an empty
		// message: a present-but-empty error used to fall through
		// and return the content as success (Audit 3 stress).
		return nil, fmt.Errorf("anthropic: API error: %s", resp.Error.describe())
	}
	if len(resp.Content) == 0 && !isAnthropicRefusal605(resp.StopReason) && !isLengthFinish610(resp.StopReason) {
		// No content blocks at all is not an answer: it used to
		// return an empty message as success (Audit 3 stress).
		// A refusal stop is exempt (anthrefusal605): it is a
		// delivered answer core turns into the filter notice.
		return nil, fmt.Errorf("anthropic: response contained no content blocks")
	}
	msg := Message{Role: "assistant"}
	for _, block := range resp.Content {
		switch block.Type {
		case "text":
			msg.Content += block.Text
		case "tool_use":
			args := "{}"
			if len(block.Input) > 0 {
				args = string(block.Input)
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{
				ID:        block.ID,
				Name:      block.Name,
				Arguments: args,
			})
		}
	}
	if msg.Content == "" && len(msg.ToolCalls) == 0 && !isAnthropicRefusal605(resp.StopReason) && !isLengthFinish610(resp.StopReason) {
		// Content blocks were present but carried nothing usable
		// (e.g. only unknown block types): still not an answer,
		// unless the provider refused (anthrefusal605).
		return nil, fmt.Errorf("anthropic: response contained no content or tool calls")
	}
	// The cache split rides along when the provider reported it:
	// estimateUsage normalises it (clamp hit, derive miss) and a
	// provider that reported no cache fields leaves the split
	// unreported, never a fabricated 0.
	logRawUsage(p.Name(), strings.TrimSpace(resp.Model), resp.Usage.raw)
	cacheHit, cacheHitOK := intPtrValue(resp.Usage.CacheReadInputTokens)
	usage := estimateUsage(req, msg, Usage{
		PromptTokens:         resp.Usage.promptTokens(),
		CompletionTokens:     resp.Usage.OutputTokens,
		TotalTokens:          resp.Usage.promptTokens() + resp.Usage.OutputTokens,
		PromptCacheHitTokens: cacheHit,
		CacheReported:        cacheHitOK,
	})
	return &ChatResponse{
		Message:      msg,
		FinishReason: mapAnthropicStopReason(resp.StopReason),
		Usage:        usage,
		ServingModel: strings.TrimSpace(resp.Model),
	}, nil
}

// Stream performs a real Anthropic SSE streaming completion: text
// deltas are delivered to fn as they arrive and tool_use blocks are
// assembled from content_block_start / content_block_delta events
// (input_json_delta fragments are concatenated into the arguments
// object). It returns the full response — content, tool calls, usage
// and finish reason — once the turn completes. The stream setup is
// retried on 429/5xx, like Chat; once events flow, a failure is
// reported, never silently restarted. If the stream yields nothing
// usable it falls back to a single Chat call and returns that
// response, so the caller never gets an empty reply with a nil error.
func (p *anthropicProvider) Stream(ctx context.Context, req ChatRequest, fn func(chunk string) error) (*ChatResponse, error) {
	if fn == nil {
		return nil, fmt.Errorf("anthropic: Stream requires a non-nil chunk callback")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	built, err := p.buildRequest(req, true)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(built)
	if err != nil {
		return nil, fmt.Errorf("anthropic: encoding stream request: %w", err)
	}
	url := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/messages"
	headersFor := func(key string) map[string]string {
		h := p.headersFor(key)
		h["Accept"] = "text/event-stream"
		return h
	}
	// totalTimeout bounds the whole Stream call — every setup
	// attempt, the scan, and the Chat fallback — so a stalled
	// provider can never eat the agent step's whole budget.
	ctx, cancel := context.WithTimeout(ctx, totalTimeout)
	defer cancel()
	for attempt := 0; attempt < maxAttempts; attempt++ {
		resp, err := doStreamRequestPool(ctx, p.client, http.MethodPost, url, p.poolForCall(), headersFor, payload, 0)
		if err != nil {
			return nil, fmt.Errorf("anthropic: stream request failed: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
			resp.Body.Close()
			return nil, apiError("anthropic", resp.StatusCode, body)
		}

		// Accumulate one entry per content block, keyed by its stream index.
		type streamBlock struct {
			typ   string // text | tool_use
			id    string
			name  string
			text  strings.Builder
			input strings.Builder
		}
		var blocks []*streamBlock
		blockAt := func(index int) *streamBlock {
			if !validStreamIndex639(index) {
				return nil // idxcap639: drop out-of-range block events
			}
			for len(blocks) <= index {
				blocks = append(blocks, &streamBlock{})
			}
			return blocks[index]
		}
		var streamUsage anthropicUsage
		outputTokens := 0
		servingModel := ""
		stopReason := ""
		emitted := 0

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		event := ""
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				// A blank line ends one SSE event: the event type
				// must not leak into the next block, or a data-only
				// line would be misrouted to the previous event.
				event = ""
				continue
			}
			if strings.HasPrefix(line, "event:") {
				event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
				continue
			}
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" {
				continue
			}
			switch event {
			case "error":
				// An explicit provider error inside the stream:
				// report it, never skip it and let the Chat
				// fallback silently mask a failure the provider
				// explicitly reported (Audit 3 stress).
				var ev struct {
					Error anthropicAPIError `json:"error"`
				}
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					resp.Body.Close()
					return nil, fmt.Errorf("anthropic: stream error event with unparseable payload: %s", bodyExcerpt([]byte(data)))
				}
				resp.Body.Close()
				return nil, fmt.Errorf("anthropic: stream error: %s", ev.Error.describe())
			case "message_start":
				var ev struct {
					Message struct {
						Model string         `json:"model"`
						Usage anthropicUsage `json:"usage"`
					} `json:"message"`
				}
				if err := json.Unmarshal([]byte(data), &ev); err == nil {
					servingModel = strings.TrimSpace(ev.Message.Model)
					streamUsage = ev.Message.Usage
					logRawUsage(p.Name(), servingModel, streamUsage.raw)
				}
			case "content_block_start":
				var ev struct {
					Index        int `json:"index"`
					ContentBlock struct {
						Type  string          `json:"type"`
						ID    string          `json:"id,omitempty"`
						Name  string          `json:"name,omitempty"`
						Input json.RawMessage `json:"input,omitempty"`
					} `json:"content_block"`
				}
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					continue
				}
				b := blockAt(ev.Index)
				if b == nil {
					continue
				}
				b.typ = ev.ContentBlock.Type
				b.id = ev.ContentBlock.ID
				b.name = ev.ContentBlock.Name
				if len(ev.ContentBlock.Input) > 0 {
					b.input.Write(ev.ContentBlock.Input)
				}
			case "content_block_delta":
				var ev struct {
					Index int `json:"index"`
					Delta struct {
						Type        string `json:"type"`
						Text        string `json:"text,omitempty"`
						PartialJSON string `json:"partial_json,omitempty"`
					} `json:"delta"`
				}
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					continue
				}
				b := blockAt(ev.Index)
				if b == nil {
					continue
				}
				switch ev.Delta.Type {
				case "text_delta":
					// A text delta for a block that never saw a
					// content_block_start (malformed server, or a
					// start event lost to a skipped line) is
					// still text: without this the chunk is
					// delivered to the callback but dropped from
					// the returned message (Audit 3 stress).
					if b.typ == "" {
						b.typ = "text"
					}
					if ev.Delta.Text != "" {
						emitted++
						b.text.WriteString(ev.Delta.Text)
						if err := fn(ev.Delta.Text); err != nil {
							resp.Body.Close()
							return nil, err
						}
					}
				case "input_json_delta":
					// Same defaulting as text: a tool_use block
					// is recognised by its input fragments even
					// without a start event. A nameless block
					// still never reaches the caller — see the
					// assembly filter below.
					if b.typ == "" {
						b.typ = "tool_use"
					}
					b.input.WriteString(ev.Delta.PartialJSON)
				}
			case "message_delta":
				var ev struct {
					Delta struct {
						StopReason string `json:"stop_reason,omitempty"`
					} `json:"delta"`
					Usage anthropicUsage `json:"usage"`
				}
				if err := json.Unmarshal([]byte(data), &ev); err == nil {
					if ev.Delta.StopReason != "" {
						stopReason = ev.Delta.StopReason
					}
					if ev.Usage.OutputTokens != 0 {
						outputTokens = ev.Usage.OutputTokens
					}
					logRawUsage(p.Name(), servingModel, ev.Usage.raw)
				}
			}
		}
		scanErr := scanner.Err()
		resp.Body.Close()
		// A tool_use block counts as usable only when it has a name:
		// a bare content_block_start with no name can never execute.
		haveToolCalls := false
		for _, b := range blocks {
			if b.typ == "tool_use" && strings.TrimSpace(b.name) != "" {
				haveToolCalls = true
				break
			}
		}
		if scanErr != nil {
			if isProgressTimeout(scanErr) && emitted == 0 && !haveToolCalls && attempt < maxAttempts-1 {
				// The stream went silent before delivering
				// anything usable: the attempt is worthless
				// and safe to repeat — nothing was shown to
				// the caller yet, so re-running the stream
				// cannot duplicate a live chunk. Set it up
				// again.
				if berr := sleepBackoff(ctx, backoffDelays[attempt]); berr != nil {
					return nil, berr
				}
				continue
			}
			// A truncated stream with usable chunks already delivered is not
			// a failure; only fall back when nothing was delivered.
			if emitted == 0 && !haveToolCalls {
				return p.streamFallback(ctx, req, fn)
			}
			return nil, fmt.Errorf("anthropic: reading stream: %w", scanErr)
		}
		var content strings.Builder
		var toolCalls []ToolCall
		for _, b := range blocks {
			switch b.typ {
			case "text":
				content.WriteString(b.text.String())
			case "tool_use":
				// A tool_use block with no name can never
				// execute (e.g. input fragments with no start
				// event): drop it, like OpenAI drops padded
				// nameless calls — it must not reach the
				// agent as a call to "".
				if strings.TrimSpace(b.name) == "" {
					continue
				}
				args := strings.TrimSpace(b.input.String())
				if args == "" {
					args = "{}"
				}
				toolCalls = append(toolCalls, ToolCall{ID: b.id, Name: b.name, Arguments: args})
			}
		}
		if emitted == 0 && len(toolCalls) == 0 && !isAnthropicRefusal605(stopReason) && !isLengthFinish610(stopReason) {
			// Nothing usable was streamed. Fall back to a plain Chat so
			// the caller still gets an answer instead of an empty reply.
			// A refusal stop is exempt (anthrefusal605): deliver it
			// instead of burning a second call that refuses again.
			return p.streamFallback(ctx, req, fn)
		}
		msg := Message{Role: "assistant", Content: content.String(), ToolCalls: toolCalls}
		cacheHit, cacheHitOK := intPtrValue(streamUsage.CacheReadInputTokens)
		usage := estimateUsage(req, msg, Usage{
			PromptTokens:         streamUsage.promptTokens(),
			CompletionTokens:     outputTokens,
			TotalTokens:          streamUsage.promptTokens() + outputTokens,
			PromptCacheHitTokens: cacheHit,
			CacheReported:        cacheHitOK,
		})
		// streamcut608: no message_delta stop_reason means the
		// stream was cut mid-flight; mapAnthropicStopReason("")
		// would call it a clean "stop".
		finishReason := mapAnthropicStopReason(stopReason)
		if stopReason == "" {
			finishReason = finishStreamTruncated608
		}
		return &ChatResponse{
			Message:      msg,
			FinishReason: finishReason,
			Usage:        usage,
			ServingModel: servingModel,
		}, nil
	}
	return nil, fmt.Errorf("anthropic: stream failed after %d attempts", maxAttempts)
}

// streamFallback runs a plain Chat and emits its content as one chunk,
// returning the full Chat response (including any tool calls it holds).
func (p *anthropicProvider) streamFallback(ctx context.Context, req ChatRequest, fn func(chunk string) error) (*ChatResponse, error) {
	resp, err := p.Chat(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("anthropic: stream fallback failed: %w", err)
	}
	if resp.Message.Content != "" {
		if err := fn(resp.Message.Content); err != nil {
			return nil, err
		}
	}
	return resp, nil
}
