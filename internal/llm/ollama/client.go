package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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
	// Think turns a reasoning model's thinking on or off. Nil leaves it to the model.
	Think *bool
	// KeepAlive is how long the server keeps the model loaded after a request.
	// Zero leaves it to the server's default.
	KeepAlive time.Duration
}

const maxResponseBytes = 1 << 20

type OllamaClient struct {
	httpClient    *http.Client
	chatURL       string
	model         string
	systemMessage string
	think         *api.ThinkValue
	keepAlive     *api.Duration
}

// bearerTransport adds the API key to requests for the configured scheme and host only,
// so a redirect elsewhere never receives it.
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
	return newClient(cfg, http.DefaultTransport)
}

func newClient(cfg Config, next http.RoundTripper) (llm.Client, error) {
	baseURL, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parsing LLM URL: %w", err)
	}

	if (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.Host == "" {
		return nil, fmt.Errorf("LLM URL must be http(s)://host[:port]")
	}

	httpClient := &http.Client{Timeout: 120 * time.Second, Transport: next}
	if cfg.APIKey != "" {
		httpClient.Transport = bearerTransport{
			apiKey: cfg.APIKey,
			scheme: baseURL.Scheme,
			host:   baseURL.Host,
			next:   next,
		}
	}

	client := &OllamaClient{
		httpClient:    httpClient,
		chatURL:       baseURL.JoinPath("api", "chat").String(),
		model:         cfg.Model,
		systemMessage: cfg.SystemMessage,
	}

	if cfg.Think != nil {
		client.think = &api.ThinkValue{Value: *cfg.Think}
	}

	if cfg.KeepAlive > 0 {
		client.keepAlive = &api.Duration{Duration: cfg.KeepAlive}
	}

	return client, nil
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

	ollamaTools := convertTools(tools)

	req := &api.ChatRequest{
		Model:    c.model,
		Messages: messages,
		Stream:   func(b bool) *bool { return &b }(false),
		Tools:    ollamaTools,
		Think:    c.think,

		KeepAlive: c.keepAlive,
	}

	resp, err := c.doChat(ctx, req)
	if err != nil {
		return "", nil, fmt.Errorf("failed to chat: %w", err)
	}

	responseText := resp.Message.Content

	var toolCalls []llm.ToolCall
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

	if responseText == "" && len(toolCalls) == 0 {
		return "", nil, fmt.Errorf("empty response from LLM")
	}

	return responseText, toolCalls, nil
}

// doChat posts the request to /api/chat. The SDK client is avoided on purpose:
// it replaces the Authorization header with a local key-file signature for
// ollama.com, which defeats API key auth.
func (c *OllamaClient) doChat(ctx context.Context, chatReq *api.ChatRequest) (*api.ChatResponse, error) {
	payload, err := json.Marshal(chatReq)
	if err != nil {
		return nil, fmt.Errorf("encoding request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("sending request: %w", err)
	}
	defer httpResp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	if httpResp.StatusCode < 200 || httpResp.StatusCode > 299 {
		var apiErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != "" {
			return nil, fmt.Errorf("status %d: %s", httpResp.StatusCode, apiErr.Error)
		}

		return nil, fmt.Errorf("status %d", httpResp.StatusCode)
	}

	var chatResp api.ChatResponse
	if err := json.Unmarshal(body, &chatResp); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}

	return &chatResp, nil
}

// convertTools passes each tool's JSON schema through a JSON round trip, so nested properties,
// items, anyOf and type lists reach the model as the tool declared them. A tool whose schema the
// Ollama types cannot hold is left out, so one odd MCP tool does not break every request.
func convertTools(tools []llm.Tool) api.Tools {
	if len(tools) == 0 {
		return nil
	}

	ollamaTools := make(api.Tools, 0, len(tools))
	for _, tool := range tools {
		params, err := toolParameters(tool.Parameters())
		if err != nil {
			slog.Warn("leaving out tool with unsupported parameter schema", "name", tool.Name(), "error", err)
			continue
		}

		ollamaTools = append(ollamaTools, api.Tool{
			Type: "function",
			Function: api.ToolFunction{
				Name:        tool.Name(),
				Description: tool.Description(),
				Parameters:  params,
			},
		})
	}

	return ollamaTools
}

// toolParameters is limited by Ollama v0.17.7's ToolProperty, which has no required, $ref,
// additionalProperties, minimum or maximum: nested required lists and $defs refs are lost, and a
// property written as `true` (any value) fails to decode and drops the whole tool.
func toolParameters(schema map[string]any) (api.ToolFunctionParameters, error) {
	var params api.ToolFunctionParameters

	data, err := json.Marshal(schema)
	if err != nil {
		return params, fmt.Errorf("encoding parameter schema: %w", err)
	}

	if err := json.Unmarshal(data, &params); err != nil {
		return params, fmt.Errorf("decoding parameter schema: %w", err)
	}

	params.Type = "object"
	if params.Properties == nil {
		params.Properties = api.NewToolPropertiesMap()
	}

	return params, nil
}
