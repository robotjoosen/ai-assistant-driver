package weather

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// newSilentServer accepts requests and never answers them, like a stalled upstream service.
func newSilentServer(t *testing.T) *httptest.Server {
	t.Helper()

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	return server
}

func TestWeatherTool_StopsWhenContextEnds(t *testing.T) {
	server := newSilentServer(t)

	tests := []struct {
		name     string
		lat, lon float64
	}{
		{"location_detection", 0, 0},
		{"forecast", 52.37, 4.9},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient(tt.lat, tt.lon)
			client.forecastURL = server.URL
			client.locationURL = server.URL
			client.client.Timeout = time.Minute

			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()

			done := make(chan error, 1)
			go func() {
				_, err := (&weatherTool{client: client}).Execute(ctx, nil)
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
		})
	}
}
