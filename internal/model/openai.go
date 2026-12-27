// Package model — OpenAI-compatible provider.
//
// Covers OpenAI itself and any OpenAI-compatible endpoint (vLLM,
// OpenRouter, Hermes-class open models, etc.) reached through the
// configured BaseURL.
package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type openAIProvider struct {
	// name is the provider name reported by Name() and used in error
	// labels. Empty means "openai" (the default); the DeepSeek and
	// OpenRouter cases in NewProvider set it to "deepseek" /
	// "openrouter" so a DeepSeek or OpenRouter endpoint is never
	// mislabelled as OpenAI.
	name   string
	cfg    ProviderConfig
	client *http.Client
	// pool is the credential pool (P2-4), built by NewProvider.
	// Nil only for hand-built providers in tests; poolForCall
	// then derives an ephemeral pool from cfg.
	pool *credentialPool
	// attempts bounds same-model internal retries; 0 = the
	// package maxAttempts. The free-pool router sets 1: it owns
	// rotation across models, so a same-model retry would only
	// delay the switch and multiply requests in a rate-limit
	// storm (M-H4).
	attempts int
}

// attemptLimit is this provider's same-model retry bound.
func (p *openAIProvider) attemptLimit() int {
	if p.attempts > 0 {
		return p.attempts
	}
	return maxAttempts
}

// poolForCall returns the provider's credential pool, deriving
// an ephemeral one from cfg for a hand-built provider that never
// went through NewProvider (rotation then works within the call,
// with no stickiness across calls).
func (p *openAIProvider) poolForCall() *credentialPool {
	if p.pool != nil {
		return p.pool
	}
	return newCredentialPool(p.Name(), p.cfg)
}

// Name reports the provider name: "openai" by default, "deepseek"
// when this client was built for a DeepSeek endpoint, "openrouter"
// when built for an OpenRouter endpoint.
func (p *openAIProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "openai"
}

// ModelName reports the model this client is configured for (the
// optional model.ModelNameProvider capability, used by the agent
// to name the serving model after a failover).
func (p *openAIProvider) ModelName() string { return p.cfg.Model }

// --- wire types ---

type openAIFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type openAITool struct {
	Type     string         `json:"type"` // "function"
	Function openAIFunction `json:"function"`
}

type openAIToolCall struct {
	ID       string                 `json:"id"`
	Index    *int                   `json:"index,omitempty"` // stream deltas only; nil = absent, distinct from 0 (F31)
	Type     string                 `json:"type,omitempty"`  // "function"
	Function openAIToolCallFunction `json:"function"`
}

// openAIToolCallFunction is one function call. Arguments is normally a
// JSON string holding a JSON object, but some OpenAI-compatible servers
// (vLLM, Ollama's OpenAI-compat endpoint, Hermes-class servers) send
// it as a JSON object instead. UnmarshalJSON accepts both shapes (plus
// null/missing) and always normalises to the JSON-object string the
// rest of the code expects, so a wire variant cannot break the loop.
type openAIToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (f *openAIToolCallFunction) UnmarshalJSON(data []byte) error {
	var raw struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	f.Name = raw.Name
	trimmed := bytes.TrimSpace(raw.Arguments)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		f.Arguments = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		f.Arguments = s
		return nil
	}
	// Object/array/number form: keep the compact JSON text.
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	compact, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f.Arguments = string(compact)
	return nil
}

type openAIMessage struct {
	Role string `json:"role"`
	// Content is a plain string when the message carries no images
	// (the historic wire shape, unchanged), or a []openAIContentPart
	// (text + image_url parts) when it does. It is any — not a
	// custom marshaller — so the no-image case serialises exactly
	// as before and no provider ever sees a parts array it did
	// not ask for.
	Content    any              `json:"content"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	// ReasoningContent is the F30 echo: set only on an assistant
	// tool-call message, only for an adapter that requires it
	// (echoesReasoningContent). A pointer so an explicitly empty
	// reasoning_content the provider sent is echoed as present
	// ("") instead of being dropped as absent.
	ReasoningContent *string `json:"reasoning_content,omitempty"`
}

// openAIContentPart is one block in a multi-part message content
// (OpenAI Chat Completions format, which DeepSeek's Vision guide
// documents for image input): a text block, or an image_url block
// carrying a base64 data URL.
type openAIContentPart struct {
	Type     string          `json:"type"` // "text" | "image_url"
	Text     string          `json:"text,omitempty"`
	ImageURL *openAIImageURL `json:"image_url,omitempty"`
	// CacheControl marks a prompt-cache breakpoint (E). Set only
	// for OpenRouter + an Anthropic model, on the stable system
	// prefix: OpenRouter forwards breakpoints to Anthropic,
	// whose caching is explicit. Automatic-cache providers
	// (OpenAI, DeepSeek, other OpenRouter models) never see the
	// field — the byte-stable prefix is their mechanism, and a
	// strict endpoint could 400 on an unknown field.
	CacheControl *openAICacheControl `json:"cache_control,omitempty"`
}

// openAICacheControl is the ephemeral cache breakpoint marker,
// same wire shape the Anthropic provider sends directly.
type openAICacheControl struct {
	Type string `json:"type"` // "ephemeral"
}

// openAIImageURL is the payload of an image_url content part: a data
// URL ("data:<mime>;base64,..."), so no image ever leaves the machine
// except inside the provider request it belongs to.
type openAIImageURL struct {
	URL string `json:"url"`
}

// imagePlaceholder marks an older message whose image was stripped
// by the history rule (see toOpenAIMessages): the turn still shows
// that a photo was sent, without re-sending its bytes.
const imagePlaceholder = "[ছবি]"

type openAIChatRequest struct {
	Model    string          `json:"model"`
	Messages []openAIMessage `json:"messages"`
	// Tools is a pointer so "absent" (nil, omitempty drops it)
	// stays distinct from "explicitly empty" (pointer to an
	// empty slice marshals as []): encoding/json omitempty
	// drops a len-0 slice even when non-nil, so a plain slice
	// cannot express the empty array the or-free aggregator
	// requires on no-tool side calls (r243).
	Tools       *[]openAITool `json:"tools,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
	MaxTokens   *int          `json:"max_tokens,omitempty"`
	Stream      bool          `json:"stream,omitempty"`
	// StreamOptions is set on streaming requests only: with
	// include_usage the provider sends one final SSE chunk
	// carrying the real usage (including the cache split) instead
	// of leaving the turn to the token estimator. Without it a
	// streamed turn can never report a cache hit — the usage was
	// silently estimated all along.
	StreamOptions *openAIStreamOptions `json:"stream_options,omitempty"`
}

// openAIStreamOptions is the OpenAI stream_options object. Only
// include_usage is used: DeepSeek and OpenAI both honour it on
// /chat/completions.
type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// openAIUsage is the usage object of an OpenAI-compatible response.
// The cache fields are pointers so "provider did not report" (nil)
// stays distinct from "reported zero": a missing field must never
// be read as a measured 0 cache hits. DeepSeek reports
// prompt_cache_hit_tokens / prompt_cache_miss_tokens and also
// prompt_tokens_details.cached_tokens (documented as the same
// number as the hit count); OpenAI reports only the details form.
type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// PromptCacheHitTokens / PromptCacheMissTokens are the
	// DeepSeek top-level fields.
	PromptCacheHitTokens  *int `json:"prompt_cache_hit_tokens,omitempty"`
	PromptCacheMissTokens *int `json:"prompt_cache_miss_tokens,omitempty"`
	PromptTokensDetails   struct {
		CachedTokens *int `json:"cached_tokens,omitempty"`
	} `json:"prompt_tokens_details,omitempty"`
	// raw is the verbatim usage object as it arrived, kept for
	// the ORION_DEBUG_USAGE raw-usage log (E): parsed counts
	// alone cannot prove a cached=0 was provider-side.
	raw json.RawMessage
}

// UnmarshalJSON captures the verbatim usage object before the
// typed decode, so the debug log can show exactly what the
// provider reported (including fields this client ignores).
func (u *openAIUsage) UnmarshalJSON(data []byte) error {
	type alias openAIUsage
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*u = openAIUsage(a)
	u.raw = append(json.RawMessage(nil), data...)
	return nil
}

// toModelUsage converts a wire usage object to the provider-neutral
// model.Usage, keeping the cache split. The hit count prefers the
// top-level prompt_cache_hit_tokens (DeepSeek) and falls back to
// prompt_tokens_details.cached_tokens (OpenAI, and DeepSeek's
// duplicate of the same number) when the top-level field is
// absent. The miss is taken from the wire when present, else
// derived as prompt − hit by estimateUsage. CacheReported is set
// whenever any cache field arrived, so a first turn that missed
// everything still reports "0 cached" honestly instead of
// "unknown".
func toModelUsage(u openAIUsage) Usage {
	out := Usage{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
	}
	hit, hitOK := intPtrValue(u.PromptCacheHitTokens)
	if !hitOK {
		hit, hitOK = intPtrValue(u.PromptTokensDetails.CachedTokens)
	}
	miss, missOK := intPtrValue(u.PromptCacheMissTokens)
	if hitOK || missOK {
		out.CacheReported = true
	}
	if hitOK {
		out.PromptCacheHitTokens = hit
	}
	if missOK {
		out.PromptCacheMissTokens = miss
	}
	return out
}

// intPtrValue returns the pointed-to int and whether the pointer
// was non-nil.
func intPtrValue(p *int) (int, bool) {
	if p == nil {
		return 0, false
	}
	return *p, true
}

type openAIChatResponse struct {
	// Model is the model the server reports serving the response:
	// for server-side selection (or-free cascade, openrouter/auto)
	// it names the concrete model behind the virtual route (M-F1).
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
			// Refusal carries a safety refusal instead of
			// content (refusal604); null on normal answers.
			Refusal string `json:"refusal,omitempty"`
			// ReasoningContent (F30): provider-private
			// reasoning returned with a tool-call message.
			// A pointer so an explicit "" stays distinct
			// from absent/null; captured transiently on
			// Message, echoed only where required.
			ReasoningContent *string          `json:"reasoning_content,omitempty"`
			ToolCalls        []openAIToolCall `json:"tool_calls,omitempty"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage openAIUsage     `json:"usage"`
	Error *openAIAPIError `json:"error,omitempty"`
}

type openAIStreamChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content string `json:"content,omitempty"`
			// Refusal fragments stream a safety refusal
			// instead of content (refusal604).
			Refusal string `json:"refusal,omitempty"`
			// ReasoningContent fragments (F30) accumulate
			// onto the returned message; they are never
			// emitted as user-visible chunks.
			ReasoningContent *string          `json:"reasoning_content,omitempty"`
			ToolCalls        []openAIToolCall `json:"tool_calls,omitempty"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason,omitempty"`
	} `json:"choices"`
	// Usage arrives on the final chunk when the request set
	// stream_options.include_usage: canonically an empty-choices
	// chunk carrying the turn's real usage, including the cache
	// split — but aggregators/proxies commonly attach it to the
	// finish-reason chunk instead, so the reader accepts both
	// completion shapes (see Stream). A provider that ignores
	// stream_options sends no usage, and the caller falls back
	// to the estimator.
	Usage *openAIUsage `json:"usage,omitempty"`
	// Error is set on SSE error events (data: {"error": {...}}): a
	// provider-side failure delivered inside a 200 stream. It must
	// surface as an error, never be skipped as an unusable chunk —
	// skipping it let the Chat fallback silently mask a failure the
	// provider explicitly reported (Audit 3 stress).
	Error *openAIAPIError `json:"error,omitempty"`
}

// openAIAPIError is one provider error object. Message may be empty
// (some servers send {"error":{"type":...}} with no message); the
// error is still an error — describe() falls back to type/code so an
// empty message can never make an error object look like success.
type openAIAPIError struct {
	Message string `json:"message"`
	Type    string `json:"type,omitempty"`
	Code    string `json:"code,omitempty"`
}

func (e *openAIAPIError) describe() string {
	if e == nil {
		return "unspecified error"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Type != "" && e.Code != "" {
		return e.Type + " (" + e.Code + ")"
	}
	if e.Type != "" {
		return e.Type
	}
	if e.Code != "" {
		return e.Code
	}
	return "unspecified error"
}

// --- conversion ---

// toOpenAIMessages converts provider-neutral messages to the
// OpenAI-compatible wire shape.
//
// History rule (vision): only the MOST RECENT user message may carry
// image parts. An older message that still holds images is sent as
// text-only — its text plus the "[ছবি]" placeholder — so a photo is
// never re-sent (as base64) on every later turn: that would
// re-charge the image tokens and bloat the context on each step.
// Tool messages stay text-only strings; their screenshot images
// are delivered after the tool-result run as user-role image_url
// content (r546, shot546.go; core eviction bounds them to the
// last 3).
// Images on assistant messages are dropped the same way as older
// photos (DeepSeek rejects images in assistant messages with a
// 400); the placeholder keeps the transcript honest about what
// was sent.
func toOpenAIMessages(msgs []Message) []openAIMessage {
	return toOpenAIMessagesEcho(msgs, false)
}

// toOpenAIMessagesEcho is toOpenAIMessages with the F30 echo
// switch: echoReasoning is true only for an adapter that
// requires reasoning_content back (echoesReasoningContent), and
// even then the field rides only on the assistant tool-call
// message it arrived with — never on user/tool/system messages,
// never on a plain assistant answer.
func toOpenAIMessagesEcho(msgs []Message, echoReasoning bool) []openAIMessage {
	// Find the last user message that carries usable images.
	lastImageIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" && len(msgs[i].Images) > 0 {
			lastImageIdx = i
			break
		}
	}
	out := make([]openAIMessage, 0, len(msgs))
	// r546: image parts from tool results, flushed as one
	// user-role image_url message after the contiguous tool run.
	var pendingToolImages []openAIContentPart
	flushToolImages := func() {
		if len(pendingToolImages) > 0 {
			out = append(out, toolImageMessage546(pendingToolImages, ""))
			pendingToolImages = nil
		}
	}
	for i, m := range msgs {
		if m.Role != "tool" && len(pendingToolImages) > 0 {
			if m.Role == "user" && len(m.Images) == 0 && len(m.ToolCalls) == 0 {
				// Merge into the following user turn: no
				// consecutive user turns (r393).
				out = append(out, toolImageMessage546(pendingToolImages, m.Content))
				pendingToolImages = nil
				continue
			}
			flushToolImages()
		}
		om := openAIMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		if echoReasoning && m.Role == "assistant" && len(m.ToolCalls) > 0 &&
			(m.ReasoningContentPresent || m.ReasoningContent != "") {
			rc := m.ReasoningContent
			om.ReasoningContent = &rc
		}
		for _, tc := range m.ToolCalls {
			args := tc.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			var call openAIToolCall
			call.ID = tc.ID
			call.Type = "function"
			call.Function.Name = tc.Name
			call.Function.Arguments = args
			om.ToolCalls = append(om.ToolCalls, call)
		}
		if len(m.Images) == 0 {
			out = append(out, om)
			continue
		}
		if m.Role == "tool" {
			// r546: tool content stays a plain string; usable
			// images queue for user-role image_url delivery
			// after the tool run (shot546.go). Core eviction
			// keeps at most the last 3 screenshot images.
			pendingToolImages = append(pendingToolImages, toolImageParts546(m)...)
			out = append(out, om)
			continue
		}
		if i == lastImageIdx {
			// Most recent user message with images: text part
			// (when there is text) plus one image_url part per
			// image. An image whose bytes are empty or whose
			// type cannot be sniffed is skipped, never sent
			// with a guessed MIME type; the MIME type is
			// sniffed from the bytes when not already set.
			parts := make([]openAIContentPart, 0, len(m.Images)+1)
			if m.Content != "" {
				parts = append(parts, openAIContentPart{Type: "text", Text: m.Content})
			}
			for _, img := range m.Images {
				if len(img.Data) == 0 {
					continue
				}
				// The MIME type is always sniffed from the
				// bytes: a declared type is never trusted.
				// An image whose type cannot be sniffed is
				// skipped, never sent with a guessed type.
				mime := SniffImageMIME(img.Data)
				if mime == "" {
					continue
				}
				parts = append(parts, openAIContentPart{
					Type:     "image_url",
					ImageURL: &openAIImageURL{URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(img.Data)},
				})
			}
			if len(parts) == 0 {
				// No text and no sendable image: plain empty
				// string, as before.
				out = append(out, om)
				continue
			}
			if len(parts) == 1 && parts[0].Type == "text" {
				// Only text survived (all images unusable):
				// keep the historic string shape.
				out = append(out, om)
				continue
			}
			om.Content = parts
			out = append(out, om)
			continue
		}
		// Older (or non-user, non-tool) message with images: text-only
		// with the placeholder, so the transcript records that
		// a photo was part of this turn without re-sending it.
		if m.Content != "" {
			om.Content = m.Content + " " + imagePlaceholder
		} else {
			om.Content = imagePlaceholder
		}
		out = append(out, om)
	}
	flushToolImages()
	return out
}

// openAIContent renders a message's content for the wire: a plain
// string when there are no images, otherwise content parts — the
// text first, then one image_url part per image (base64 data URL).
// The MIME type is always sniffed from the bytes (see
// SniffImageMIME): a declared type is never trusted, and an image
// whose type cannot be sniffed (or whose data is empty) is skipped,
// so a malformed image degrades to text instead of producing a 400;
// when every image is skipped the content is the plain string.
func openAIContent(m Message) any {
	if len(m.Images) == 0 {
		return m.Content
	}
	parts := []openAIContentPart{}
	if strings.TrimSpace(m.Content) != "" {
		parts = append(parts, openAIContentPart{Type: "text", Text: m.Content})
	}
	for _, img := range m.Images {
		if len(img.Data) == 0 {
			continue
		}
		mime := SniffImageMIME(img.Data)
		if mime == "" {
			continue
		}
		parts = append(parts, openAIContentPart{
			Type:     "image_url",
			ImageURL: &openAIImageURL{URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(img.Data)},
		})
	}
	if len(parts) == 0 {
		return m.Content
	}
	// A text-only parts list is still returned as parts when an
	// image was present but skipped: the caller already decided
	// this message is image-bearing, and a single text part is a
	// valid content shape.
	return parts
}

func toOpenAITools(tools []ToolDefinition) []openAITool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]openAITool, 0, len(tools))
	for _, t := range tools {
		out = append(out, openAITool{
			Type: "function",
			Function: openAIFunction{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		})
	}
	return out
}

func (p *openAIProvider) buildRequest(req ChatRequest, stream bool) openAIChatRequest {
	r := openAIChatRequest{
		Model:    p.cfg.Model,
		Messages: toOpenAIMessagesEcho(toolFreeMessages(req), p.echoesReasoningContent()),
		Stream:   stream,
	}
	if tools := toOpenAITools(req.Tools); tools != nil {
		r.Tools = &tools
	} else if p.Name() == "or-free" {
		// r243: no-tool side calls (auto-compaction summariser,
		// other side tasks) omitted `tools` entirely and the
		// or-free aggregator's cascade/upstream 400'd on the
		// missing array, so compaction failed while history
		// pressure sat at 93-100%. Send an explicit empty
		// array for or-free only; every other provider keeps
		// the field absent, byte-identical to before.
		empty := []openAITool{}
		r.Tools = &empty
	}
	// E: OpenRouter + Anthropic model — explicit cache_control
	// on the stable system prefix (first message, when it is the
	// system prompt). Volatile recall sections ride after the
	// history as later system messages and never carry a
	// breakpoint, so per-turn churn cannot invalidate the cached
	// prefix. The prefix bytes are otherwise unchanged: the
	// system text rides as one text part, byte-identical across
	// turns (stable-prefix discipline, M-H2).
	if p.Name() == "openrouter" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.cfg.Model)), "anthropic/") &&
		len(r.Messages) > 0 && r.Messages[0].Role == "system" {
		if text, ok := r.Messages[0].Content.(string); ok && strings.TrimSpace(text) != "" {
			r.Messages[0].Content = []openAIContentPart{{
				Type:         "text",
				Text:         text,
				CacheControl: &openAICacheControl{Type: "ephemeral"},
			}}
		}
	}
	if stream {
		// Ask for the usage chunk on the final SSE event: without
		// it a streamed turn can never report the cache split —
		// the usage would be silently estimated instead. This is
		// the READ side only: DeepSeek (and OpenAI) cache the
		// stable history prefix server-side automatically, with
		// no request flag to enable it — the same prefix sent
		// again is served from cache. A provider that ignores
		// stream_options simply sends no usage chunk and the
		// caller falls back to the estimator.
		r.StreamOptions = &openAIStreamOptions{IncludeUsage: true}
	}
	if req.Temperature != nil {
		r.Temperature = req.Temperature
	}
	if req.MaxTokens != 0 {
		m := req.MaxTokens
		r.MaxTokens = &m
	}
	return r
}

// headers returns the headers for the pool's sticky key. Used
// by one-shot requests that do not rotate (the /models probe);
// Chat/Stream build per-key headers through headersFor so
// rotation can swap the credential.
func (p *openAIProvider) headers() map[string]string {
	return p.headersFor(p.poolForCall().currentKey())
}

// headersFor builds the headers for one pool key. An empty key
// sends NO Authorization header: keyless providers (or-free,
// custom against a local endpoint) must not present an empty
// credential -- some local servers reject a malformed Bearer
// header.
func (p *openAIProvider) headersFor(key string) map[string]string {
	h := map[string]string{"Content-Type": "application/json"}
	if strings.TrimSpace(key) != "" {
		h["Authorization"] = "Bearer " + key
	}
	return h
}

// Chat performs one OpenAI-compatible chat completion.
func (p *openAIProvider) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(p.buildRequest(req, false))
	if err != nil {
		return nil, fmt.Errorf("%s: encoding request: %w", p.Name(), err)
	}
	url := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/chat/completions"
	status, body, err := doWithRetryPool(ctx, p.client, http.MethodPost, url, p.poolForCall(), p.headersFor, payload, p.attemptLimit())
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, apiError(p.Name(), status, body)
	}
	var resp openAIChatResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%s: decoding response: %w (body: %s)", p.Name(), err, bodyExcerpt(body))
	}
	if resp.Error != nil {
		// Any error object is a failure, even with an empty
		// message: a present-but-empty error used to fall through
		// and return the choices as success (Audit 3 stress).
		return nil, fmt.Errorf("%s: API error: %s", p.Name(), resp.Error.describe())
	}
	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("%s: response contained no choices", p.Name())
	}
	choice := resp.Choices[0]
	// refusal604: a safety refusal rides in message.refusal with
	// content null — merge it before the empty check below, or
	// the refusal dies as an empty-response error.
	content, finishReason := applyRefusal604(choice.Message.Content, choice.Message.Refusal, choice.FinishReason)
	msg := Message{Role: choice.Message.Role, Content: content}
	if choice.Message.ReasoningContent != nil {
		// F30: capture transiently (json:"-" on Message);
		// echoed only by an adapter that requires it, on
		// the next request of this turn.
		msg.ReasoningContent = *choice.Message.ReasoningContent
		msg.ReasoningContentPresent = true
	}
	if msg.Role == "" {
		msg.Role = "assistant"
	}
	for _, tc := range choice.Message.ToolCalls {
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	if msg.Content == "" && len(msg.ToolCalls) == 0 && !isLengthFinish610(finishReason) && !isFilteredFinish611(finishReason) {
		// An empty reply with no tool calls is not an answer:
		// returning it as success hands the agent loop a blank
		// turn (Audit 3 stress). A null content with tool calls
		// is legitimate and unaffected.
		return nil, fmt.Errorf("%s: response contained no content or tool calls", p.Name())
	}
	// The wire usage carries the cache split (toModelUsage); a
	// provider that reports no usage leaves the estimator to fill
	// the counts, and a provider that reports no cache fields
	// leaves the split unreported, never a fabricated 0.
	logRawUsage(p.Name(), strings.TrimSpace(resp.Model), resp.Usage.raw)
	usage := estimateUsage(req, msg, toModelUsage(resp.Usage))
	return &ChatResponse{Message: msg, FinishReason: finishReason, Usage: usage, ServingModel: strings.TrimSpace(resp.Model)}, nil
}

// Stream performs a streaming completion, calling fn for each content
// delta as it arrives, and returns the full response: the accumulated
// content, any tool calls the model requested, and the finish reason.
// Tool-call deltas are merged by present index and ID (F31; arguments arrive
// as fragments and are concatenated). The stream setup is retried on
// 429/5xx, like Chat; once chunks flow, a failure is reported, never
// silently restarted. If the SSE stream yields nothing usable (no
// content and no tool calls — e.g. role-only deltas), it falls back to
// a single Chat call and returns that response instead, so the caller
// never gets an empty reply with a nil error.
func (p *openAIProvider) Stream(ctx context.Context, req ChatRequest, fn func(chunk string) error) (*ChatResponse, error) {
	if fn == nil {
		return nil, fmt.Errorf("%s: Stream requires a non-nil chunk callback", p.Name())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(p.buildRequest(req, true))
	if err != nil {
		return nil, fmt.Errorf("%s: encoding stream request: %w", p.Name(), err)
	}
	url := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/chat/completions"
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
	for attempt := 0; attempt < p.attemptLimit(); attempt++ {
		resp, err := doStreamRequestPool(ctx, p.client, http.MethodPost, url, p.poolForCall(), headersFor, payload, p.attemptLimit())
		if err != nil {
			return nil, fmt.Errorf("%s: stream request failed: %w", p.Name(), err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
			resp.Body.Close()
			return nil, apiError(p.Name(), resp.StatusCode, body)
		}

		var content strings.Builder
		var refusal strings.Builder // refusal604 fragments
		var reasoning strings.Builder
		reasoningPresent := false // F30: any reasoning_content fragment arrived
		toolCalls := &streamToolCallAccF31{}
		var streamUsage *openAIUsage
		servingModel := ""
		finishReason := ""
		sawDone := false // streamcut608: [DONE] terminal marker
		emitted := 0
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				sawDone = true
				break
			}
			var chunk openAIStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				continue
			}
			if m := strings.TrimSpace(chunk.Model); m != "" {
				servingModel = m
			}
			if chunk.Usage != nil {
				// Usage is accepted on any chunk that signals
				// completion: the dedicated final chunk (empty
				// choices / empty delta) that
				// stream_options.include_usage produces, OR a
				// finish-reason chunk — aggregators/proxies
				// commonly attach the final usage object there
				// instead, and dropping that shape left every
				// streamed turn estimated with cached=0
				// (night-2 root cause). Usage riding only on a
				// mid-stream content/tool chunk (delta, no
				// finish_reason) is a cumulative snapshot and
				// stays ignored. Accepted usage is assigned,
				// never summed: when both shapes arrive the
				// last one wins (see
				// TestStreamChunkUsageIsNeverSummed).
				finished := false
				hasDelta := false
				for _, choice := range chunk.Choices {
					if choice.FinishReason != "" {
						finished = true
					}
					if choice.Delta.Content != "" || choice.Delta.Refusal != "" || choice.Delta.ReasoningContent != nil || len(choice.Delta.ToolCalls) > 0 {
						hasDelta = true
					}
				}
				if finished || !hasDelta {
					streamUsage = chunk.Usage
				}
			}
			if chunk.Error != nil {
				// An explicit provider error inside the
				// stream: report it, never skip it and
				// let the Chat fallback mask it.
				resp.Body.Close()
				return nil, fmt.Errorf("%s: stream error: %s", p.Name(), chunk.Error.describe())
			}
			for _, choice := range chunk.Choices {
				if choice.Delta.Content != "" {
					emitted++
					content.WriteString(choice.Delta.Content)
					if err := fn(choice.Delta.Content); err != nil {
						resp.Body.Close()
						return nil, err
					}
				}
				// refusal604: refusal fragments emit live
				// like content, so the owner sees the
				// refusal as it streams.
				if choice.Delta.Refusal != "" {
					emitted++
					refusal.WriteString(choice.Delta.Refusal)
					if err := fn(choice.Delta.Refusal); err != nil {
						resp.Body.Close()
						return nil, err
					}
				}
				// F30: reasoning fragments accumulate for
				// the same-turn echo; never emitted via fn
				// (provider-private, not user-visible).
				if choice.Delta.ReasoningContent != nil {
					reasoningPresent = true
					reasoning.WriteString(*choice.Delta.ReasoningContent)
				}
				if len(choice.Delta.ToolCalls) > 0 {
					toolCalls.merge(choice.Delta.ToolCalls)
				}
				if choice.FinishReason != "" {
					finishReason = choice.FinishReason
				}
			}
		}
		scanErr := scanner.Err()
		resp.Body.Close()
		// A merged call counts as usable only when it has a name;
		// a nameless fragment can never execute.
		haveToolCalls := toolCalls.hasNamed()
		if scanErr != nil {
			if isProgressTimeout(scanErr) && emitted == 0 && !haveToolCalls && attempt < p.attemptLimit()-1 {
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
			return nil, fmt.Errorf("%s: reading stream: %w", p.Name(), scanErr)
		}
		// F31: only unambiguous calls with complete JSON arguments
		// may execute, and a truncated stream (no finish_reason,
		// no [DONE]) executes none of them.
		// refusal604: merge streamed refusal fragments into the
		// delivered content (finish applied after defaulting).
		mergedContent, mergedFinish := applyRefusal604(content.String(), refusal.String(), finishReason)
		msg := Message{Role: "assistant", Content: mergedContent}
		if reasoningPresent {
			msg.ReasoningContent = reasoning.String()
			msg.ReasoningContentPresent = true
		}
		msg.ToolCalls = toolCalls.finalize(finishReason != "" || sawDone)
		if emitted == 0 && len(msg.ToolCalls) == 0 && !isLengthFinish610(finishReason) && !isFilteredFinish611(finishReason) {
			// Nothing usable was streamed — including a valid SSE stream
			// of role-only (empty) deltas, which previously returned nil
			// having delivered nothing. Fall back to a plain Chat so the
			// caller still gets an answer instead of an empty reply.
			return p.streamFallback(ctx, req, fn)
		}
		if finishReason == "" {
			// streamcut608: no finish_reason chunk and no [DONE]
			// means the stream was cut mid-flight, not a clean
			// stop — report it so core marks the answer cut.
			if !sawDone {
				finishReason = finishStreamTruncated608
			} else if len(msg.ToolCalls) > 0 {
				finishReason = "tool_calls"
			} else {
				finishReason = "stop"
			}
		}
		// refusal604: a refusal finish wins over the plain-stop
		// default, never over tool_calls/length/content_filter.
		if refusal.Len() > 0 && len(msg.ToolCalls) == 0 {
			finishReason = mergedFinish
		}
		// A usage chunk arrived (stream_options.include_usage was
		// honoured): report the provider's real counts, cache
		// split included. Otherwise the provider left usage at
		// zero and the estimator fills the counts — with no cache
		// data, so the split stays unreported rather than a
		// fabricated 0 hits.
		if streamUsage != nil {
			logRawUsage(p.Name(), servingModel, streamUsage.raw)
		} else {
			logRawUsage(p.Name(), servingModel, nil)
		}
		var usage Usage
		if streamUsage != nil {
			usage = estimateUsage(req, msg, toModelUsage(*streamUsage))
		} else {
			usage = estimateUsage(req, msg, Usage{})
		}
		return &ChatResponse{Message: msg, FinishReason: finishReason, Usage: usage, ServingModel: servingModel}, nil
	}
	return nil, fmt.Errorf("%s: stream failed after %d attempts", p.Name(), p.attemptLimit())
}

// streamFallback runs a plain Chat and emits its content as one chunk,
// returning the full Chat response (including any tool calls it holds).
func (p *openAIProvider) streamFallback(ctx context.Context, req ChatRequest, fn func(chunk string) error) (*ChatResponse, error) {
	resp, err := p.Chat(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("%s: stream fallback failed: %w", p.Name(), err)
	}
	if resp.Message.Content != "" {
		if err := fn(resp.Message.Content); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

func joinContents(msgs []Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
		b.WriteString("\n")
		// F30: echoed reasoning is prompt tokens on the wire;
		// the estimator must count it or estimated turns
		// understate the request that actually went out.
		if m.ReasoningContent != "" {
			b.WriteString(m.ReasoningContent)
			b.WriteString("\n")
		}
	}
	return b.String()
}
