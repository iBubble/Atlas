package proxy

import "srvor-webui/internal/promptexpand"

// PromptExpander aliases the shared promptexpand.Expander for proxy handlers and HTTP routes.
type PromptExpander = promptexpand.Expander

// NewPromptExpander creates a shared prompt expander backed by local Qwen3.8-27B.
func NewPromptExpander(llmBaseURL string) *PromptExpander {
	return promptexpand.New(llmBaseURL)
}
