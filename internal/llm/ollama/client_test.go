package ollama

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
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
