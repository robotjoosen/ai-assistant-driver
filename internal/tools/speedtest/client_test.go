package speedtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testBodySize = 4 << 20

func newTestClient(downloadURL, latencyURL string) *Client {
	client := NewClient()
	client.downloadURL, client.latencyURL = downloadURL, latencyURL

	return client
}

func TestMeasureDownloadSpeed_ExcludesHeaderDelay(t *testing.T) {
	const headerDelay = 500 * time.Millisecond

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(headerDelay):
		case <-r.Context().Done():
			return
		}

		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(make([]byte, testBodySize)); err != nil {
			t.Errorf("writing body: %v", err)
		}
	}))
	defer server.Close()

	speed, err := newTestClient(server.URL, server.URL).measureDownloadSpeed(context.Background())
	if err != nil {
		t.Fatalf("measureDownloadSpeed() error = %v", err)
	}

	// Counting the header delay would cap the speed at the body size over that delay.
	withDelayMbps := float64(testBodySize*8) / headerDelay.Seconds() / 1e6
	if speed <= 2*withDelayMbps {
		t.Errorf("speed = %.1f Mbps, want above %.1f Mbps (twice the speed if the header delay counted)",
			speed, 2*withDelayMbps)
	}
}

func TestMeasureDownloadSpeed_StopsAtBudget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)

		chunk := make([]byte, 1024)
		for {
			if _, err := w.Write(chunk); err != nil {
				return
			}

			w.(http.Flusher).Flush()

			select {
			case <-time.After(time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}))
	defer server.Close()

	client := newTestClient(server.URL, server.URL)
	client.downloadBudget = 200 * time.Millisecond

	start := time.Now()

	speed, err := client.measureDownloadSpeed(context.Background())
	if err != nil {
		t.Fatalf("measureDownloadSpeed() error = %v, want the speed of what arrived within the budget", err)
	}

	if speed <= 0 {
		t.Errorf("speed = %v, want above 0", speed)
	}

	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %s, want it to stop near the %s budget", elapsed, client.downloadBudget)
	}
}

func TestMeasureDownloadSpeed_Errors(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name:    "bad_status",
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
		},
		{
			name:    "empty_body",
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(tt.handler)
			defer server.Close()

			if _, err := newTestClient(server.URL, server.URL).measureDownloadSpeed(context.Background()); err == nil {
				t.Error("measureDownloadSpeed() error = nil, want an error")
			}
		})
	}
}

func TestMeasureDownloadSpeed_StopsWhenCallerCancels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := newTestClient(server.URL, server.URL).measureDownloadSpeed(ctx); err == nil {
		t.Error("measureDownloadSpeed() error = nil, want the cancellation")
	}
}

func TestGetSpeedtest_ReportsLatencyAndSpeed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/down") {
			if _, err := w.Write(make([]byte, testBodySize)); err != nil {
				t.Errorf("writing body: %v", err)
			}
		}
	}))
	defer server.Close()

	result, err := newTestClient(server.URL+"/down", server.URL+"/ping").GetSpeedtest(context.Background())
	if err != nil {
		t.Fatalf("GetSpeedtest() error = %v", err)
	}

	if result.DownloadSpeedMbps <= 0 || result.LatencyMs < 0 || result.Timestamp.IsZero() {
		t.Errorf("result = %+v, want a speed, a latency and a timestamp", result)
	}
}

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

	client := newTestClient(server.URL, server.URL)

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
