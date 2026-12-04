package speedtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"time"
)

const (
	// A 25 MB file: large enough that the transfer, not the connection setup, dominates.
	defaultDownloadURL = "https://speed.cloudflare.com/__down?bytes=25000000"
	defaultLatencyURL  = "https://speed.cloudflare.com/__down?bytes=0"
	// The download stops after this long, so a slow link reports a speed instead of a timeout.
	defaultDownloadBudget = 10 * time.Second
)

type Client struct {
	client         *http.Client
	downloadURL    string
	latencyURL     string
	downloadBudget time.Duration
}

type SpeedtestResult struct {
	DownloadSpeedMbps float64   `json:"download_speed_mbps"`
	LatencyMs         int       `json:"latency_ms"`
	Timestamp         time.Time `json:"timestamp"`
}

func NewClient() *Client {
	return &Client{
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		downloadURL:    defaultDownloadURL,
		latencyURL:     defaultLatencyURL,
		downloadBudget: defaultDownloadBudget,
	}
}

func (c *Client) GetSpeedtest(ctx context.Context) (*SpeedtestResult, error) {
	slog.Info("starting speedtest")

	latency, err := c.measureLatency(ctx)
	if err != nil {
		slog.Warn("failed to measure latency", "error", err)
		latency = 0
	}

	downloadSpeed, err := c.measureDownloadSpeed(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to measure download speed: %w", err)
	}

	slog.Info("speedtest completed", "download_mbps", downloadSpeed, "latency_ms", latency)

	return &SpeedtestResult{
		DownloadSpeedMbps: downloadSpeed,
		LatencyMs:         latency,
		Timestamp:         time.Now().UTC(),
	}, nil
}

// measureLatency times a tiny request from the moment it has a connection to the response
// headers, so DNS, TCP and TLS setup do not count.
func (c *Client) measureLatency(ctx context.Context) (int, error) {
	var connected time.Time

	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected = time.Now() }}

	traceCtx := httptrace.WithClientTrace(ctx, trace)

	req, err := http.NewRequestWithContext(traceCtx, http.MethodGet, c.latencyURL, nil)
	if err != nil {
		return 0, fmt.Errorf("creating latency request: %w", err)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("requesting latency probe: %w", err)
	}
	defer closeBody(resp.Body)

	return int(time.Since(connected).Milliseconds()), nil
}

// measureDownloadSpeed counts the body bytes that arrive after the response headers, for up to
// downloadBudget, and returns megabits per second.
func (c *Client) measureDownloadSpeed(ctx context.Context) (float64, error) {
	downloadCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, c.downloadURL, nil)
	if err != nil {
		return 0, fmt.Errorf("creating download request: %w", err)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("requesting download: %w", err)
	}
	defer closeBody(resp.Body)

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	start := time.Now()
	budget := time.AfterFunc(c.downloadBudget, cancel)

	bytesRead, err := io.Copy(io.Discard, resp.Body)
	elapsed := time.Since(start)
	budgetSpent := !budget.Stop()

	if err != nil && !(budgetSpent && errors.Is(err, context.Canceled) && ctx.Err() == nil) {
		return 0, fmt.Errorf("reading download: %w", err)
	}

	if bytesRead == 0 || elapsed <= 0 {
		return 0, errors.New("download returned no data")
	}

	return float64(bytesRead*8) / elapsed.Seconds() / 1_000_000, nil
}

func closeBody(body io.Closer) {
	if err := body.Close(); err != nil {
		slog.Debug("closing speedtest response body", "error", err)
	}
}
