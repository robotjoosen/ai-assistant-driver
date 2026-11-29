package speedtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSpeedtestTool_StopsWhenContextEnds(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	client := NewClient()
	client.latencyURL = server.URL
	client.downloadURLs = []string{server.URL, server.URL}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := (&speedtestTool{client: client}).Execute(ctx, nil)
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Error("Execute() returned no error for a server that never answered")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Execute() kept waiting after its context ended")
	}
}
