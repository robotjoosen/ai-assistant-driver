package weather

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

const forecastReply = `{"latitude":48.85,"longitude":2.35,"timezone":"Europe/Paris",
"current":{"temperature_2m":12.5,"weather_code":1},
"hourly":{"time":["2026-11-29T00:00"],"temperature_2m":[11],"weather_code":[2],
"precipitation_probability":[40]},
"daily":{"time":[],"temperature_2m_max":[],"temperature_2m_min":[],"weather_code":[],
"precipitation_sum":[],"sunrise":[],"sunset":[]}}`

// newForecastServer answers like Open-Meteo and records the latitude of each request.
func newForecastServer(t *testing.T, status int, body string, latitudes *[]string) *httptest.Server {
	t.Helper()

	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*latitudes = append(*latitudes, r.URL.Query().Get("latitude"))
		mu.Unlock()

		w.WriteHeader(status)
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("writing forecast: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func TestGetWeather_FailedLocationDetectionIsNotPinned(t *testing.T) {
	var latitudes []string
	forecast := newForecastServer(t, http.StatusOK, forecastReply, &latitudes)

	calls := 0
	location := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}

		if _, err := w.Write([]byte(`{"status":"success","lat":48.85,"lon":2.35}`)); err != nil {
			t.Errorf("writing location: %v", err)
		}
	}))
	t.Cleanup(location.Close)

	client := NewClient(0, 0)
	client.forecastURL = forecast.URL
	client.locationURL = location.URL

	if _, err := client.GetWeather(context.Background()); err == nil {
		t.Fatal("GetWeather() succeeded although the location could not be detected")
	}

	if _, err := client.GetWeather(context.Background()); err != nil {
		t.Fatalf("GetWeather() after detection recovered: error = %v", err)
	}

	if len(latitudes) != 1 || latitudes[0] != "48.8500" {
		t.Errorf("forecast requested for latitudes %v, want [48.8500]", latitudes)
	}
}

// Run with -race: two weather calls at once both fill in the detected location.
func TestGetWeather_ParallelCallsShareDetection(t *testing.T) {
	var latitudes []string
	forecast := newForecastServer(t, http.StatusOK, forecastReply, &latitudes)

	location := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte(`{"status":"success","lat":48.85,"lon":2.35}`)); err != nil {
			t.Errorf("writing location: %v", err)
		}
	}))
	t.Cleanup(location.Close)

	client := NewClient(0, 0)
	client.forecastURL = forecast.URL
	client.locationURL = location.URL

	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := client.GetWeather(context.Background()); err != nil {
				t.Errorf("GetWeather() error = %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestGetWeather_RejectsErrorStatus(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{"rate_limited", http.StatusTooManyRequests, `{"error":true,"reason":"Too many requests"}`},
		{"bad_request", http.StatusBadRequest, `{"error":true,"reason":"Latitude must be in range"}`},
		{"server_error", http.StatusInternalServerError, ``},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var latitudes []string
			forecast := newForecastServer(t, tt.status, tt.body, &latitudes)

			client := NewClient(52.37, 4.9)
			client.forecastURL = forecast.URL

			if data, err := client.GetWeather(context.Background()); err == nil {
				t.Errorf("GetWeather() = %+v, want an error for status %d", data.Current, tt.status)
			}
		})
	}
}

func TestGetWeather_HourlyPrecipitationIsAProbability(t *testing.T) {
	var latitudes []string
	forecast := newForecastServer(t, http.StatusOK, forecastReply, &latitudes)

	client := NewClient(48.85, 2.35)
	client.forecastURL = forecast.URL

	data, err := client.GetWeather(context.Background())
	if err != nil {
		t.Fatalf("GetWeather() error = %v", err)
	}

	encoded, err := json.Marshal(data.Hourly)
	if err != nil {
		t.Fatalf("encoding hourly forecast: %v", err)
	}

	if !strings.Contains(string(encoded), `"precipitation_probability":40`) {
		t.Errorf("hourly forecast %s does not report precipitation_probability 40", encoded)
	}
}

func TestGetWeather_ShortSeriesDoNotPanic(t *testing.T) {
	short := `{"hourly":{"time":["a","b"],"temperature_2m":[1,2],"weather_code":[0]},
"daily":{"time":["d"],"temperature_2m_max":[3]}}`

	var latitudes []string
	forecast := newForecastServer(t, http.StatusOK, short, &latitudes)

	client := NewClient(48.85, 2.35)
	client.forecastURL = forecast.URL

	data, err := client.GetWeather(context.Background())
	if err != nil {
		t.Fatalf("GetWeather() error = %v", err)
	}

	if len(data.Hourly) != 0 || len(data.Daily) != 0 {
		t.Errorf("GetWeather() kept incomplete rows: hourly %+v, daily %+v", data.Hourly, data.Daily)
	}
}

func TestWeatherTool_TakesNoLocation(t *testing.T) {
	params := (&weatherTool{}).Parameters()

	if properties, ok := params["properties"].(map[string]any); ok && properties["location"] != nil {
		t.Error("weather tool advertises a location parameter it does not use")
	}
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
