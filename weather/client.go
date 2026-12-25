package weather

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/httpclient"
)

const (
	requestTimeout = 3 * time.Second
	cacheLifetime  = 20 * time.Minute

	modeKey = "demo:weather_mode"
	// Every cached value needs a lifetime, and MySQL timestamps end in 2038...
	modeLifetime = 365 * 24 * time.Hour
)

type Mode string

const (
	ModeLive      Mode = "live"
	ModeHeavyRain Mode = "heavy_rain"
	ModeSunny     Mode = "sunny"
)

type Client struct {
	http *httpclient.Client
	lat  float64
	lng  float64
}

func NewClient(baseURL string, lat, lng float64) *Client {
	return &Client{
		http: httpclient.BaseURL(baseURL).Timeout(requestTimeout),
		lat:  lat,
		lng:  lng,
	}
}

func (c *Client) Current(ctx context.Context) Context {
	return c.At(ctx, c.lat, c.lng)
}

// At never fails: a lookup that can't be completed is reported in WeatherStatus.
func (c *Client) At(ctx context.Context, lat, lng float64) Context {
	if override, ok := demoOverride(ctx); ok {
		return override
	}

	latitude, longitude := formatCoordinate(lat), formatCoordinate(lng)
	key := "weather:" + latitude + "," + longitude

	cached, ok, err := cache.Get[Context](ctx, key)
	if err != nil {
		slog.WarnContext(ctx, "The cached weather couldn't be read.", "error", err)
	}
	if ok && cached.WeatherStatus == statusOK {
		return cached
	}

	current, err := c.fetch(ctx, latitude, longitude)
	if err != nil {
		slog.WarnContext(ctx, "The weather provider is unavailable.", "error", err)
		return unavailable()
	}

	if err := cache.Put(ctx, key, current, cacheLifetime); err != nil {
		slog.WarnContext(ctx, "The weather couldn't be cached.", "error", err)
	}

	return current
}

func SetMode(ctx context.Context, mode Mode) error {
	switch mode {
	case ModeLive:
		return cache.Forget(ctx, modeKey)
	case ModeHeavyRain, ModeSunny:
		return cache.Put(ctx, modeKey, mode, modeLifetime)
	default:
		return fmt.Errorf("unknown weather mode %q", mode)
	}
}

type forecast struct {
	Current struct {
		Temperature   *float64 `json:"temperature_2m"`
		Precipitation *float64 `json:"precipitation"`
		WeatherCode   *int     `json:"weather_code"`
	} `json:"current"`
}

func (c *Client) fetch(ctx context.Context, latitude, longitude string) (Context, error) {
	body, err := c.http.
		QueryParam("latitude", latitude).
		QueryParam("longitude", longitude).
		QueryParam("current", "temperature_2m,precipitation,weather_code").
		GetJSON[forecast](ctx, "/v1/forecast")
	if err != nil {
		return Context{}, err
	}

	current := body.Current
	if current.Temperature == nil || current.Precipitation == nil || current.WeatherCode == nil {
		return Context{}, errors.New("the forecast is missing current conditions")
	}

	return observed(*current.WeatherCode, *current.Precipitation, *current.Temperature, "open-meteo"), nil
}

func demoOverride(ctx context.Context) (Context, bool) {
	mode, _, err := cache.Get[Mode](ctx, modeKey)
	if err != nil {
		slog.WarnContext(ctx, "The demo weather mode couldn't be read.", "error", err)
		return Context{}, false
	}

	switch mode {
	case ModeHeavyRain:
		return observed(65, 12, 24, "demo_override"), true
	case ModeSunny:
		return observed(0, 0, 31, "demo_override"), true
	default:
		return Context{}, false
	}
}

func formatCoordinate(degrees float64) string {
	return strconv.FormatFloat(degrees, 'f', 4, 64)
}
