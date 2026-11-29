package ollama

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

const chatReply = `{"message":{"role":"assistant","content":"hi"},"done":true}`

func newTestServer(t *testing.T, status int, gotAuth *string) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}

		*gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(status)

		if status == http.StatusOK {
			if _, err := w.Write([]byte(chatReply)); err != nil {
				t.Errorf("writing reply: %v", err)
			}
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func TestClient_SendsBearerToken(t *testing.T) {
	var gotAuth string
	server := newTestServer(t, http.StatusOK, &gotAuth)

	client, err := NewClient(Config{URL: server.URL, APIKey: "k", Model: "m"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	text, _, err := client.Chat(context.Background(), "hello", "", nil)
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	if text != "hi" {
		t.Errorf("expected text hi, got %q", text)
	}

	if gotAuth != "Bearer k" {
		t.Errorf("expected Authorization %q, got %q", "Bearer k", gotAuth)
	}
}

func TestClient_NoAuthHeaderWithoutKey(t *testing.T) {
	var gotAuth string
	server := newTestServer(t, http.StatusOK, &gotAuth)

	client, err := NewClient(Config{URL: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	if _, _, err := client.Chat(context.Background(), "hello", "", nil); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	if gotAuth != "" {
		t.Errorf("expected no Authorization header, got %q", gotAuth)
	}
}

func TestClient_UnauthorizedReturnsError(t *testing.T) {
	var gotAuth string
	server := newTestServer(t, http.StatusUnauthorized, &gotAuth)

	client, err := NewClient(Config{URL: server.URL, APIKey: "bad", Model: "m"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	text, _, err := client.Chat(context.Background(), "hello", "", nil)
	if err == nil {
		t.Fatal("expected an error for 401 response")
	}

	if text != "" {
		t.Errorf("expected empty text, got %q", text)
	}
}

func TestNewClient_RejectsBadURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{"control_character", "http://exa\x7fmple.com"},
		{"missing_scheme", "localhost:11434"},
		{"empty", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewClient(Config{URL: tt.url, Model: "m"}); err == nil {
				t.Errorf("expected error for URL %q", tt.url)
			}
		})
	}
}

func TestNewClient_BearerNotSentOnCrossHostRedirect(t *testing.T) {
	var otherAuth, otherSeen string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherSeen = r.URL.Path
		otherAuth = r.Header.Get("Authorization")

		if _, err := w.Write([]byte(chatReply)); err != nil {
			t.Errorf("writing reply: %v", err)
		}
	}))
	t.Cleanup(other.Close)

	var firstAuth string
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstAuth = r.Header.Get("Authorization")
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(first.Close)

	client, err := NewClient(Config{URL: first.URL, APIKey: "secret", Model: "m"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if _, _, err := client.Chat(context.Background(), "hi", "", nil); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	if firstAuth != "Bearer secret" {
		t.Errorf("configured host got Authorization %q, want the bearer token", firstAuth)
	}
	if otherSeen == "" {
		t.Fatal("redirect target was never reached")
	}
	if otherAuth != "" {
		t.Errorf("redirect target got Authorization %q, want none", otherAuth)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func newFakeClient(t *testing.T, cfg Config, status int, body string, gotAuth *string) llm.Client {
	t.Helper()

	client, err := newClient(cfg, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.Host != "ollama.com" || req.URL.Path != "/api/chat" {
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
		}
		if gotAuth != nil {
			*gotAuth = req.Header.Get("Authorization")
		}

		return jsonResponse(status, body), nil
	}))
	if err != nil {
		t.Fatalf("newClient() error = %v", err)
	}

	return client
}

func TestChat_OllamaComHostUsesBearerWithoutKeyFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	var gotAuth string
	client := newFakeClient(t, Config{URL: "https://ollama.com", APIKey: "k", Model: "m"},
		http.StatusOK, chatReply, &gotAuth)

	text, _, err := client.Chat(context.Background(), "hello", "", nil)
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	if text != "hi" {
		t.Errorf("expected text hi, got %q", text)
	}

	if gotAuth != "Bearer k" {
		t.Errorf("expected Authorization %q, got %q", "Bearer k", gotAuth)
	}
}

func TestChat_ParsesToolCalls(t *testing.T) {
	body := `{"message":{"role":"assistant","content":"","tool_calls":[` +
		`{"id":"call_1","function":{"name":"get_weather","arguments":{"city":"Amsterdam"}}}]},"done":true}`
	client := newFakeClient(t, Config{URL: "https://ollama.com", Model: "m"}, http.StatusOK, body, nil)

	_, calls, err := client.Chat(context.Background(), "weather?", "", nil)
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}

	if calls[0].ID != "call_1" || calls[0].Name != "get_weather" || calls[0].Arguments["city"] != "Amsterdam" {
		t.Errorf("unexpected tool call %+v", calls[0])
	}
}

func TestChat_ErrorStatusMessageWithoutSecret(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   []string
	}{
		{"json_error", http.StatusUnauthorized, `{"error":"unauthorized"}`, []string{"401", "unauthorized"}},
		{"non_json_body", http.StatusInternalServerError, "boom", []string{"500"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newFakeClient(t, Config{URL: "https://ollama.com", APIKey: "super-secret", Model: "m"},
				tt.status, tt.body, nil)

			_, _, err := client.Chat(context.Background(), "hello", "", nil)
			if err == nil {
				t.Fatal("expected an error")
			}

			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}

			if strings.Contains(err.Error(), "super-secret") {
				t.Errorf("error %q leaks the API key", err)
			}
		})
	}
}

func TestChat_EmptyResponseIsError(t *testing.T) {
	client := newFakeClient(t, Config{URL: "https://ollama.com", Model: "m"}, http.StatusOK,
		`{"message":{"role":"assistant","content":""},"done":true}`, nil)

	if _, _, err := client.Chat(context.Background(), "hello", "", nil); err == nil {
		t.Fatal("expected an error for an empty response")
	}
}

func TestClient_SendsThinkAndKeepAliveOnlyWhenSet(t *testing.T) {
	tests := []struct {
		name          string
		cfg           Config
		wantThink     string
		wantKeepAlive string
	}{
		{"unset", Config{Model: "m"}, "", ""},
		{"think_off", Config{Model: "m", Think: boolPtr(false)}, "false", ""},
		{"think_on_keep_alive", Config{Model: "m", Think: boolPtr(true), KeepAlive: 30 * time.Minute}, "true", "30m0s"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body map[string]any

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decoding request: %v", err)
				}

				if _, err := w.Write([]byte(chatReply)); err != nil {
					t.Errorf("writing reply: %v", err)
				}
			}))
			t.Cleanup(server.Close)

			tt.cfg.URL = server.URL

			client, err := NewClient(tt.cfg)
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}

			if _, _, err := client.Chat(context.Background(), "hello", "", nil); err != nil {
				t.Fatalf("Chat() error = %v", err)
			}

			if got := fmt.Sprint(body["think"]); (tt.wantThink == "") != (body["think"] == nil) || (tt.wantThink != "" && got != tt.wantThink) {
				t.Errorf("think = %v, want %q", body["think"], tt.wantThink)
			}

			if got := fmt.Sprint(body["keep_alive"]); (tt.wantKeepAlive == "") != (body["keep_alive"] == nil) || (tt.wantKeepAlive != "" && got != tt.wantKeepAlive) {
				t.Errorf("keep_alive = %v, want %q", body["keep_alive"], tt.wantKeepAlive)
			}
		})
	}
}

func boolPtr(b bool) *bool { return &b }

type schemaTool struct {
	params map[string]any
}

func (s schemaTool) Name() string               { return "schema_tool" }
func (s schemaTool) Description() string        { return "a tool" }
func (s schemaTool) Parameters() map[string]any { return s.params }

func (s schemaTool) Execute(context.Context, map[string]any) (string, error) {
	return "", nil
}

func TestConvertTools_LeavesOutUnsupportedSchema(t *testing.T) {
	odd := schemaTool{params: map[string]any{"properties": map[string]any{"anything": true}}}
	good := schemaTool{params: map[string]any{}}

	got := convertTools([]llm.Tool{odd, good})
	if len(got) != 1 {
		t.Fatalf("convertTools() returned %d tools, want 1", len(got))
	}
}

func TestChat_SendsToolSchemaIntact(t *testing.T) {
	nested := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tags": map[string]any{
				"type": "array", "description": "Tags", "items": map[string]any{"type": "string"},
			},
			"note": map[string]any{"type": []any{"string", "null"}},
			"target": map[string]any{
				"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}},
			},
			"filter": map[string]any{
				"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}},
			},
		},
		"required": []string{"tags"},
	}

	tests := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{
			name:   "nested_mcp_schema",
			params: nested,
			want: `{"type":"object","properties":{` +
				`"tags":{"type":"array","description":"Tags","items":{"type":"string"}},` +
				`"note":{"type":["string","null"]},` +
				`"target":{"anyOf":[{"type":"string"},{"type":"integer"}]},` +
				`"filter":{"type":"object","properties":{"name":{"type":"string"}}}},` +
				`"required":["tags"]}`,
		},
		{name: "no_parameters", params: nil, want: `{"type":"object","properties":{}}`},
		{name: "empty_parameters", params: map[string]any{}, want: `{"type":"object","properties":{}}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body struct {
				Tools []struct {
					Function struct {
						Parameters json.RawMessage `json:"parameters"`
					} `json:"function"`
				} `json:"tools"`
			}

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decoding request: %v", err)
				}

				if _, err := w.Write([]byte(chatReply)); err != nil {
					t.Errorf("writing reply: %v", err)
				}
			}))
			t.Cleanup(server.Close)

			client, err := NewClient(Config{URL: server.URL, Model: "m"})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}

			tools := []llm.Tool{schemaTool{params: tt.params}}
			if _, _, err := client.Chat(context.Background(), "hello", "", tools); err != nil {
				t.Fatalf("Chat() error = %v", err)
			}

			if len(body.Tools) != 1 {
				t.Fatalf("sent %d tools, want 1", len(body.Tools))
			}

			var got, want any
			if err := json.Unmarshal(body.Tools[0].Function.Parameters, &got); err != nil {
				t.Fatalf("decoding sent parameters: %v", err)
			}
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatalf("decoding want: %v", err)
			}

			if !reflect.DeepEqual(got, want) {
				t.Errorf("parameters = %s, want %s", body.Tools[0].Function.Parameters, tt.want)
			}
		})
	}
}
