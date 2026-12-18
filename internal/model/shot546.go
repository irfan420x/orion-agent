package model

import "encoding/base64"

// r546 (Atlas 2026-12-18 21:46 deepseek vision order): tool-result
// images (screenshot/ground) were rendered as image_url array
// content INSIDE role:"tool" messages. Strict OpenAI-compatible
// upstreams take string content on tool messages; DeepSeek read a
// screenshot correctly via user-role image_url (Atlas direct-API
// proof, 1304 tok) while the Orion screenshot turn saw only the
// JSON summary + file path and wandered into code_exec x4 to the
// 64515-token ceiling. Tool messages now stay text-only strings
// and their images are delivered immediately after the contiguous
// tool-result run as user-role image_url content (toOpenAIMessages),
// with an explicit instruction not to inspect the file with tools.
// Anthropic tool_result image blocks and Ollama native images are
// proven shapes and unchanged.

// toolImage546Text rides with delivered tool images so the model
// reads the attached image instead of chasing the file path in
// the tool result JSON.
const toolImage546Text = "[tool image attached: the screenshot/capture from the tool result above is included as an image in this message — read the image directly and answer from what you see; do not use code_exec or file tools to inspect the image file]"

// toolImageParts546 renders a tool message's usable images as
// image_url parts. Empty/unsniffable images are skipped, never
// sent with a guessed MIME type (same rule as user images).
func toolImageParts546(m Message) []openAIContentPart {
	var parts []openAIContentPart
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
	return parts
}

// toolImageMessage546 builds the user-role delivery message for
// pending tool image parts, optionally carrying trailing user
// text merged into the same turn (no consecutive user turns).
func toolImageMessage546(parts []openAIContentPart, trailingText string) openAIMessage {
	content := make([]openAIContentPart, 0, len(parts)+2)
	content = append(content, openAIContentPart{Type: "text", Text: toolImage546Text})
	content = append(content, parts...)
	if trailingText != "" {
		content = append(content, openAIContentPart{Type: "text", Text: trailingText})
	}
	return openAIMessage{Role: "user", Content: content}
}
