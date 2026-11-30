package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	forecastURL = "https://api.open-meteo.com/v1/forecast"
	locationURL = "http://ip-api.com/json/"
)

type Client struct {
	// mu guards latitude and longitude, which the first successful detection fills in.
	mu          sync.Mutex
	latitude    float64
	longitude   float64
	client      *http.Client
	forecastURL string
	locationURL string
}

type WeatherData struct {
	Location Location `json:"location"`
	Current  Current  `json:"current"`
	Hourly   []Hourly `json:"hourly"`
	Daily    []Daily  `json:"daily"`
}

type Location struct {
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	Timezone string  `json:"timezone"`
	Name     string  `json:"name,omitempty"`
}

type Current struct {
	Temperature         float64 `json:"temperature"`
	ApparentTemperature float64 `json:"apparent_temperature"`
	Humidity            int     `json:"humidity"`
	WindSpeed           float64 `json:"wind_speed"`
	WindDirection       int     `json:"wind_direction"`
	WeatherCode         int     `json:"weather_code"`
	WeatherDescription  string  `json:"weather_description"`
	IsDay               bool    `json:"is_day"`
	UVIndex             float64 `json:"uv_index"`
	Precipitation       float64 `json:"precipitation"`
}

type Hourly struct {
	Time               string  `json:"time"`
	Temperature        float64 `json:"temperature"`
	WeatherCode        int     `json:"weather_code"`
	WeatherDescription string  `json:"weather_description"`
	// PrecipitationProbability is the chance of precipitation in percent.
	PrecipitationProbability float64 `json:"precipitation_probability"`
}

type Daily struct {
	Date               string  `json:"date"`
	TemperatureMax     float64 `json:"temperature_max"`
	TemperatureMin     float64 `json:"temperature_min"`
	WeatherCode        int     `json:"weather_code"`
	WeatherDescription string  `json:"weather_description"`
	PrecipitationSum   float64 `json:"precipitation_sum"`
	Sunrise            string  `json:"sunrise"`
	Sunset             string  `json:"sunset"`
}

func NewClient(latitude, longitude float64) *Client {
	return &Client{
		latitude:  latitude,
		longitude: longitude,
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
		forecastURL: forecastURL,
		locationURL: locationURL,
	}
}

func (c *Client) GetWeather(ctx context.Context) (*WeatherData, error) {
	lat, lon, err := c.location(ctx)
	if err != nil {
		return nil, err
	}

	return c.fetchWeather(ctx, lat, lon)
}

// location returns the configured coordinates, or detects them from the public IP address.
// Only a successful detection is kept, so a failure at boot is retried on the next call.
func (c *Client) location(ctx context.Context) (float64, float64, error) {
	c.mu.Lock()
	lat, lon := c.latitude, c.longitude
	c.mu.Unlock()

	if lat != 0 || lon != 0 {
		return lat, lon, nil
	}

	// Detected without the lock so a parallel call is not held past its own context.
	lat, lon, err := c.detectLocation(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to detect location; set WEATHER_LATITUDE and WEATHER_LONGITUDE: %w", err)
	}

	c.mu.Lock()
	c.latitude, c.longitude = lat, lon
	c.mu.Unlock()

	return lat, lon, nil
}

func (c *Client) detectLocation(ctx context.Context) (float64, float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.locationURL, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to create location request: %w", err)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to request location: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("location service answered status %d", resp.StatusCode)
	}

	var result struct {
		Status string  `json:"status"`
		Lat    float64 `json:"lat"`
		Lon    float64 `json:"lon"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, 0, fmt.Errorf("failed to parse location: %w", err)
	}

	if result.Status != "success" {
		return 0, 0, fmt.Errorf("location service answered status %q", result.Status)
	}

	return result.Lat, result.Lon, nil
}

func (c *Client) fetchWeather(ctx context.Context, lat, lon float64) (*WeatherData, error) {
	url := fmt.Sprintf(
		"%s?latitude=%.4f&longitude=%.4f&current=temperature_2m,apparent_temperature,relative_humidity_2m,precipitation,weather_code,wind_speed_10m,wind_direction_10m,is_day,uv_index&hourly=temperature_2m,weather_code,precipitation_probability&daily=weather_code,temperature_2m_max,temperature_2m_min,precipitation_sum,sunrise,sunset&timezone=auto&forecast_days=7",
		c.forecastURL, lat, lon,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch weather: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var apiErr struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(body, &apiErr) == nil && apiErr.Reason != "" {
			return nil, fmt.Errorf("weather service answered status %d: %s", resp.StatusCode, apiErr.Reason)
		}

		return nil, fmt.Errorf("weather service answered status %d", resp.StatusCode)
	}

	var raw struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Timezone  string  `json:"timezone"`
		Current   struct {
			Temperature         float64 `json:"temperature_2m"`
			ApparentTemperature float64 `json:"apparent_temperature"`
			Humidity            int     `json:"relative_humidity_2m"`
			Precipitation       float64 `json:"precipitation"`
			WeatherCode         int     `json:"weather_code"`
			WindSpeed           float64 `json:"wind_speed_10m"`
			WindDirection       int     `json:"wind_direction_10m"`
			IsDay               int     `json:"is_day"`
			UVIndex             float64 `json:"uv_index"`
		} `json:"current"`
		Hourly struct {
			Time                     []string  `json:"time"`
			Temperature              []float64 `json:"temperature_2m"`
			WeatherCode              []int     `json:"weather_code"`
			PrecipitationProbability []float64 `json:"precipitation_probability"`
		} `json:"hourly"`
		Daily struct {
			Time             []string  `json:"time"`
			TemperatureMax   []float64 `json:"temperature_2m_max"`
			TemperatureMin   []float64 `json:"temperature_2m_min"`
			WeatherCode      []int     `json:"weather_code"`
			PrecipitationSum []float64 `json:"precipitation_sum"`
			Sunrise          []string  `json:"sunrise"`
			Sunset           []string  `json:"sunset"`
		} `json:"daily"`
	}

	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse weather response: %w", err)
	}

	weather := &WeatherData{
		Location: Location{
			Lat:      raw.Latitude,
			Lon:      raw.Longitude,
			Timezone: raw.Timezone,
		},
		Current: Current{
			Temperature:         raw.Current.Temperature,
			ApparentTemperature: raw.Current.ApparentTemperature,
			Humidity:            raw.Current.Humidity,
			WindSpeed:           raw.Current.WindSpeed,
			WindDirection:       raw.Current.WindDirection,
			WeatherCode:         raw.Current.WeatherCode,
			WeatherDescription:  getWeatherDescription(raw.Current.WeatherCode),
			IsDay:               raw.Current.IsDay == 1,
			UVIndex:             raw.Current.UVIndex,
			Precipitation:       raw.Current.Precipitation,
		},
	}

	// The series are parallel arrays; a short one must not index out of range.
	hours := min(24, len(raw.Hourly.Time), len(raw.Hourly.Temperature), len(raw.Hourly.WeatherCode),
		len(raw.Hourly.PrecipitationProbability))
	for i := range hours {
		weather.Hourly = append(weather.Hourly, Hourly{
			Time:                     raw.Hourly.Time[i],
			Temperature:              raw.Hourly.Temperature[i],
			WeatherCode:              raw.Hourly.WeatherCode[i],
			WeatherDescription:       getWeatherDescription(raw.Hourly.WeatherCode[i]),
			PrecipitationProbability: raw.Hourly.PrecipitationProbability[i],
		})
	}

	days := min(len(raw.Daily.Time), len(raw.Daily.TemperatureMax), len(raw.Daily.TemperatureMin),
		len(raw.Daily.WeatherCode), len(raw.Daily.PrecipitationSum), len(raw.Daily.Sunrise),
		len(raw.Daily.Sunset))
	for i := range days {
		weather.Daily = append(weather.Daily, Daily{
			Date:               raw.Daily.Time[i],
			TemperatureMax:     raw.Daily.TemperatureMax[i],
			TemperatureMin:     raw.Daily.TemperatureMin[i],
			WeatherCode:        raw.Daily.WeatherCode[i],
			WeatherDescription: getWeatherDescription(raw.Daily.WeatherCode[i]),
			PrecipitationSum:   raw.Daily.PrecipitationSum[i],
			Sunrise:            raw.Daily.Sunrise[i],
			Sunset:             raw.Daily.Sunset[i],
		})
	}

	return weather, nil
}

func getWeatherDescription(code int) string {
	descriptions := map[int]string{
		0:  "Clear sky",
		1:  "Mainly clear",
		2:  "Partly cloudy",
		3:  "Overcast",
		45: "Fog",
		48: "Depositing rime fog",
		51: "Light drizzle",
		53: "Moderate drizzle",
		55: "Dense drizzle",
		56: "Light freezing drizzle",
		57: "Dense freezing drizzle",
		61: "Slight rain",
		63: "Moderate rain",
		65: "Heavy rain",
		66: "Light freezing rain",
		67: "Heavy freezing rain",
		71: "Slight snow fall",
		73: "Moderate snow fall",
		75: "Heavy snow fall",
		77: "Snow grains",
		80: "Slight rain showers",
		81: "Moderate rain showers",
		82: "Violent rain showers",
		85: "Slight snow showers",
		86: "Heavy snow showers",
		95: "Thunderstorm",
		96: "Thunderstorm with slight hail",
		99: "Thunderstorm with heavy hail",
	}

	if desc, ok := descriptions[code]; ok {
		return desc
	}

	return "Unknown"
}
