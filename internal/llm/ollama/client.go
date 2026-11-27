package ollama

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/ollama/ollama/api"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

type Config struct {
	URL           string
	APIKey        string
	Model         string
	SystemMessage string
}

type OllamaClient struct {
	client        *api.Client
	model         string
	systemMessage string
}

// bearerTransport adds the API key as a bearer token to requests for the
// configured scheme and host only, so a redirect elsewhere never receives it.
type bearerTransport struct {
	apiKey string
	scheme string
	host   string
	next   http.RoundTripper
}

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != t.scheme || req.URL.Host != t.host {
		return t.next.RoundTrip(req)
	}

	// RoundTrippers must not modify the caller's request.
	authed := req.Clone(req.Context())
	authed.Header.Set("Authorization", "Bearer "+t.apiKey)

	return t.next.RoundTrip(authed)
}

// NewClient builds a client for a local Ollama or Ollama Cloud. The API key is
// only sent when set.
func NewClient(cfg Config) (llm.Client, error) {
	baseURL, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parsing LLM URL: %w", err)
	}

	if (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.Host == "" {
		return nil, fmt.Errorf("LLM URL must be http(s)://host[:port]")
	}

	httpClient := &http.Client{Timeout: 120 * time.Second}
	if cfg.APIKey != "" {
		httpClient.Transport = bearerTransport{
			apiKey: cfg.APIKey,
			scheme: baseURL.Scheme,
			host:   baseURL.Host,
			next:   http.DefaultTransport,
		}
	}

	return &OllamaClient{
		client:        api.NewClient(baseURL, httpClient),
		model:         cfg.Model,
		systemMessage: cfg.SystemMessage,
	}, nil
}

func (c *OllamaClient) Chat(ctx context.Context, prompt string, conversationContext string, tools []llm.Tool) (string, []llm.ToolCall, error) {
	messages := []api.Message{}

	if c.systemMessage != "" {
		messages = append(messages, api.Message{
			Role:    "system",
			Content: c.systemMessage,
		})
	}

	if conversationContext != "" {
		messages = append(messages, api.Message{
			Role:    "user",
			Content: conversationContext,
		})
	}

	messages = append(messages, api.Message{
		Role:    "user",
		Content: prompt,
	})

	ollamaTools := c.convertTools(tools)

	req := &api.ChatRequest{
		Model:    c.model,
		Messages: messages,
		Stream:   func(b bool) *bool { return &b }(false),
		Tools:    ollamaTools,
	}

	var responseText string
	var toolCalls []llm.ToolCall

	err := c.client.Chat(ctx, req, func(resp api.ChatResponse) error {
		responseText = resp.Message.Content

		if len(resp.Message.ToolCalls) > 0 {
			for _, tc := range resp.Message.ToolCalls {
				argsMap := make(map[string]any)
				for k, v := range tc.Function.Arguments.ToMap() {
					argsMap[k] = v
				}

				toolCalls = append(toolCalls, llm.ToolCall{
					ID:        tc.ID,
					Name:      tc.Function.Name,
					Arguments: argsMap,
				})
			}
		}
		return nil
	})

	if err != nil {
		return "", nil, fmt.Errorf("failed to chat: %w", err)
	}

	if responseText == "" && len(toolCalls) == 0 {
		return "", nil, fmt.Errorf("empty response from LLM")
	}

	return responseText, toolCalls, nil
}

func (c *OllamaClient) convertTools(tools []llm.Tool) api.Tools {
	if len(tools) == 0 {
		return nil
	}

	ollamaTools := make(api.Tools, len(tools))
	for i, tool := range tools {
		ollamaTools[i] = api.Tool{
			Type: "function",
			Function: api.ToolFunction{
				Name:        tool.Name(),
				Description: tool.Description(),
				Parameters: api.ToolFunctionParameters{
					Type:       "object",
					Properties: convertToolParams(tool.Parameters()),
					Required:   extractRequiredParams(tool.Parameters()),
				},
			},
		}
	}

	return ollamaTools
}

func convertToolParams(params map[string]any) *api.ToolPropertiesMap {
	if params == nil {
		return nil
	}

	props := api.NewToolPropertiesMap()

	if obj, ok := params["properties"].(map[string]any); ok {
		for name, prop := range obj {
			if propMap, ok := prop.(map[string]any); ok {
				tp := api.ToolProperty{}
				if t, ok := propMap["type"].(string); ok {
					tp.Type = api.PropertyType{t}
				}
				if desc, ok := propMap["description"].(string); ok {
					tp.Description = desc
				}
				if enum, ok := propMap["enum"].([]any); ok {
					tp.Enum = enum
				}
				props.Set(name, tp)
			}
		}
	}

	return props
}

func extractRequiredParams(params map[string]any) []string {
	if req, ok := params["required"].([]any); ok {
		result := make([]string, len(req))
		for i, r := range req {
			if s, ok := r.(string); ok {
				result[i] = s
			}
		}
		return result
	}
	return nil
}
