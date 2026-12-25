package feature_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/models"
	"app/tests"
)

const (
	weatherPath   = "/api/tools/weather-context"
	forecastURL   = "https://weather.test/v1/forecast*"
	storeCacheKey = "weather:-6.5944,106.7892"
)

type weatherResponse struct {
	ConditionCode     int     `json:"condition_code"`
	Description       string  `json:"description"`
	PrecipitationMM   float64 `json:"precipitation_mm"`
	TempC             float64 `json:"temp_c"`
	TrafficMultiplier float64 `json:"traffic_multiplier"`
	Source            string  `json:"source"`
	WeatherStatus     string  `json:"weather_status"`
}

var unavailableWeather = weatherResponse{
	Description:       "UNKNOWN",
	TrafficMultiplier: 1,
	Source:            "unavailable",
	WeatherStatus:     "UNAVAILABLE",
}

func newWeatherClient(t *testing.T, env map[string]string, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return tests.New(t, append([]laraveltest.Option{laraveltest.Env(map[string]string{
		"WEATHER_BASE_URL": "https://weather.test",
		"STORE_LATITUDE":   "",
		"STORE_LONGITUDE":  "",
	}), laraveltest.Env(env)}, with...)...)
}

func fakeForecast(client *laraveltest.Client, answer httpclienttest.Answer) *httpclienttest.Fake {
	return httpclienttest.New(client).PreventStrayRequests().Respond(forecastURL, answer)
}

func forecast(code int) httpclienttest.Response {
	return httpclienttest.JSON(map[string]any{
		"current": map[string]any{
			"temperature_2m": 23.4,
			"precipitation":  7.5,
			"weather_code":   code,
		},
	})
}

func getWeather(t *testing.T, client *laraveltest.Client, path string) weatherResponse {
	t.Helper()
	resp := client.GetJSON(path).AssertOK()

	var weather weatherResponse
	decoder := json.NewDecoder(strings.NewReader(resp.Body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&weather); err != nil {
		t.Fatal(err)
	}
	return weather
}

func assertWeather(t *testing.T, got, want weatherResponse) {
	t.Helper()
	if got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
}

func TestWeatherMapsHeavyRain(t *testing.T) {
	client := newWeatherClient(t, nil)
	provider := fakeForecast(client, forecast(65))

	assertWeather(t, getWeather(t, client, weatherPath), weatherResponse{
		ConditionCode:     65,
		Description:       "HEAVY_RAIN",
		PrecipitationMM:   7.5,
		TempC:             23.4,
		TrafficMultiplier: 0.55,
		Source:            "open-meteo",
		WeatherStatus:     "OK",
	})

	provider.AssertSent(func(req *httpclienttest.Request) bool {
		sent, err := url.Parse(req.URL)
		if err != nil {
			return false
		}
		query := sent.Query()
		return req.Method == http.MethodGet &&
			query.Get("latitude") == "-6.5944" &&
			query.Get("longitude") == "106.7892" &&
			query.Get("current") == "temperature_2m,precipitation,weather_code"
	})
}

func TestWeatherMapsConditionCodes(t *testing.T) {
	conditions := []struct {
		description string
		multiplier  float64
		codes       []int
	}{
		{"HEAVY_RAIN", 0.55, []int{65, 67, 82, 95, 96, 99}},
		{"LIGHT_RAIN", 0.80, []int{51, 57, 61, 63, 66, 80, 81}},
		{"CLEAR", 1, []int{0, 3, 48, 50, 64, 71, 85}},
	}

	client := newWeatherClient(t, nil)
	code := 0
	fakeForecast(client, httpclienttest.AnswerFunc(func(*httpclienttest.Request) httpclienttest.Answer {
		return forecast(code)
	}))

	for _, condition := range conditions {
		for _, code = range condition.codes {
			client.Travel(time.Hour)
			got := getWeather(t, client, weatherPath)
			if got.ConditionCode != code || got.Description != condition.description || got.TrafficMultiplier != condition.multiplier {
				t.Errorf("code %d: expected %s x%v, got %+v", code, condition.description, condition.multiplier, got)
			}
		}
	}
}

func TestWeatherIsCached(t *testing.T) {
	client := newWeatherClient(t, nil)
	client.TravelTo(time.Date(2026, time.December, 25, 8, 0, 0, 0, time.UTC))
	provider := fakeForecast(client, forecast(65))

	first := getWeather(t, client, weatherPath)
	client.Travel(19 * time.Minute)
	assertWeather(t, getWeather(t, client, weatherPath), first)
	provider.AssertSentCount(1)

	getWeather(t, client, weatherPath+"?lat=-6.2&lng=106.8")
	provider.AssertSentCount(2)

	client.Travel(2 * time.Minute)
	getWeather(t, client, weatherPath)
	provider.AssertSentCount(3)
}

func TestWeatherDegradesWhenProviderFails(t *testing.T) {
	failures := map[string]httpclienttest.Answer{
		"failed connection":   httpclienttest.FailedConnection(),
		"server error":        forecast(65).WithStatus(http.StatusServiceUnavailable),
		"client error":        forecast(65).WithStatus(http.StatusTooManyRequests),
		"empty body":          httpclienttest.Status(http.StatusOK),
		"malformed JSON":      httpclienttest.Text(`{"current":`),
		"no current weather":  httpclienttest.JSON(map[string]any{}),
		"missing code":        httpclienttest.Text(`{"current":{"temperature_2m":23,"precipitation":1}}`),
		"missing temperature": httpclienttest.Text(`{"current":{"precipitation":1,"weather_code":65}}`),
		"null precipitation":  httpclienttest.Text(`{"current":{"temperature_2m":23,"precipitation":null,"weather_code":65}}`),
	}

	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			client := newWeatherClient(t, nil)
			provider := fakeForecast(client, httpclienttest.NewSequence(failure).WhenEmpty(forecast(65)))

			assertWeather(t, getWeather(t, client, weatherPath), unavailableWeather)

			if got := getWeather(t, client, weatherPath); got.Source != "open-meteo" {
				t.Fatalf("expected the failure not to be cached, got %+v", got)
			}
			provider.AssertSentCount(2)
		})
	}
}

func TestWeatherDegradesWhenProviderHangs(t *testing.T) {
	release := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-release
	}))
	t.Cleanup(provider.Close)
	t.Cleanup(func() { close(release) })

	client := newWeatherClient(t, map[string]string{"WEATHER_BASE_URL": provider.URL})

	started := time.Now()
	assertWeather(t, getWeather(t, client, weatherPath), unavailableWeather)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("expected the lookup to give up after about 3 seconds, took %s", elapsed)
	}
}

func TestWeatherSurvivesUnreadableCache(t *testing.T) {
	client := newWeatherClient(t, nil)
	provider := fakeForecast(client, forecast(65))
	for _, key := range []string{"demo:weather_mode", storeCacheKey} {
		if err := cache.Put(client.Context(), key, []int{1}, time.Hour); err != nil {
			t.Fatal(err)
		}
	}

	if got := getWeather(t, client, weatherPath); got.Source != "open-meteo" {
		t.Fatalf("expected live weather, got %+v", got)
	}
	provider.AssertSentCount(1)
}

func TestWeatherIgnoresIncompleteCache(t *testing.T) {
	for name, cached := range map[string]any{
		"empty object": map[string]any{},
		"null":         nil,
		"unavailable":  map[string]any{"weather_status": "UNAVAILABLE", "traffic_multiplier": 1},
	} {
		t.Run(name, func(t *testing.T) {
			client := newWeatherClient(t, nil)
			provider := fakeForecast(client, forecast(65))
			if err := cache.Put(client.Context(), storeCacheKey, cached, time.Hour); err != nil {
				t.Fatal(err)
			}

			for range 2 {
				if got := getWeather(t, client, weatherPath); got.Source != "open-meteo" || got.TrafficMultiplier != 0.55 {
					t.Fatalf("expected live weather, got %+v", got)
				}
			}
			provider.AssertSentCount(1)
		})
	}
}

func TestWeatherSurvivesCacheOutage(t *testing.T) {
	client := newWeatherClient(t, map[string]string{
		"CACHE_STORE": "redis",
		"REDIS_URL":   "redis://127.0.0.1:1?max_retries=-1",
	})
	fakeForecast(client, forecast(65))

	if got := getWeather(t, client, weatherPath); got.Source != "open-meteo" || got.TrafficMultiplier != 0.55 {
		t.Fatalf("expected live weather, got %+v", got)
	}
}

func TestWeatherUsesConfiguredStoreLocation(t *testing.T) {
	client := newWeatherClient(t, map[string]string{"STORE_LATITUDE": "-7.7956", "STORE_LONGITUDE": "110.3695"})
	provider := fakeForecast(client, forecast(0))

	getWeather(t, client, weatherPath)

	assertForecastRequestedAt(t, provider, "-7.7956", "110.3695")
}

func TestWeatherUsesRequestedLocation(t *testing.T) {
	client := newWeatherClient(t, nil)
	provider := fakeForecast(client, forecast(0))

	getWeather(t, client, weatherPath+"?lat=0&lng=-180")

	assertForecastRequestedAt(t, provider, "0.0000", "-180.0000")
}

func assertForecastRequestedAt(t *testing.T, provider *httpclienttest.Fake, lat, lng string) {
	t.Helper()
	provider.AssertSentCount(1)
	provider.AssertSent(func(req *httpclienttest.Request) bool {
		sent, err := url.Parse(req.URL)
		return err == nil && sent.Query().Get("latitude") == lat && sent.Query().Get("longitude") == lng
	})
}

func TestWeatherRejectsInvalidLocation(t *testing.T) {
	client := newWeatherClient(t, nil)
	provider := fakeForecast(client, forecast(0))

	for query, field := range map[string]string{
		"?lat=-6.2":              "lng",
		"?lng=106.8":             "lat",
		"?lat=&lng=106.8":        "lat",
		"?lat=91&lng=106.8":      "lat",
		"?lat=-6.2&lng=180.5":    "lng",
		"?lat=bogor&lng=indo":    "lat",
		"?lat=NaN&lng=106.8":     "lat",
		"?lat=91":                "lat",
		"?lat=-6.2&lng=Infinity": "lng",
	} {
		resp := client.GetJSON(weatherPath + query).AssertStatus(http.StatusBadRequest)

		var body struct {
			Errors map[string][]string `json:"errors"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Errors[field]) == 0 {
			t.Errorf("%s: expected an error on %s, got %s", query, field, resp.Body)
		}
	}
	provider.AssertNothingSent()
}

func TestWeatherOverrideSkipsProvider(t *testing.T) {
	client := newWeatherClient(t, nil)
	provider := fakeForecast(client, forecast(3))

	resp := client.PutJSON("/api/demo/weather-mode", map[string]any{"mode": "heavy_rain"}).AssertOK()
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Mode != "heavy_rain" {
		t.Fatalf("expected mode heavy_rain, got %q", body.Mode)
	}

	assertOverride(t, client, 65, "HEAVY_RAIN", 0.55)
	client.Travel(30 * 24 * time.Hour)
	assertOverride(t, client, 65, "HEAVY_RAIN", 0.55)

	client.PutJSON("/api/demo/weather-mode", map[string]any{"mode": "sunny"}).AssertOK()
	assertOverride(t, client, 0, "CLEAR", 1)
	provider.AssertNothingSent()

	client.PutJSON("/api/demo/weather-mode", map[string]any{"mode": "live"}).AssertOK()
	if got := getWeather(t, client, weatherPath); got.Source != "open-meteo" || got.ConditionCode != 3 {
		t.Fatalf("expected live weather, got %+v", got)
	}
}

func assertOverride(t *testing.T, client *laraveltest.Client, code int, description string, multiplier float64) {
	t.Helper()
	got := getWeather(t, client, weatherPath)
	if got.Source != "demo_override" || got.WeatherStatus != "OK" || got.ConditionCode != code ||
		got.Description != description || got.TrafficMultiplier != multiplier {
		t.Fatalf("expected %s override, got %+v", description, got)
	}
}

func TestWeatherModeRejectsUnknownValue(t *testing.T) {
	client := newWeatherClient(t, nil)

	for _, body := range []map[string]any{{"mode": "snow"}, {}} {
		client.PutJSON("/api/demo/weather-mode", body).
			AssertStatus(http.StatusUnprocessableEntity).
			AssertInvalid("mode")
	}
}

func TestResetScenarioSetsWeatherMode(t *testing.T) {
	client := newWeatherClient(t, nil)
	provider := fakeForecast(client, forecast(3))
	croissant := models.MenuItem{
		SKUCode:       "PST-ALM",
		Name:          "Almond Croissant",
		Category:      models.CategoryPastry,
		BasePrice:     numeric.FromInt(32000),
		ActivePrice:   numeric.FromInt(32000),
		UnitCOGS:      numeric.FromInt(14000),
		PackagingCost: numeric.FromInt(3000),
		IsPerishable:  true,
	}
	if err := model.Create(client.Context(), &croissant); err != nil {
		t.Fatal(err)
	}

	client.PostJSON("/api/demo/reset-scenario", map[string]any{"preset": "rainy_tuesday"}).AssertOK()
	assertOverride(t, client, 65, "HEAVY_RAIN", 0.55)

	client.PostJSON("/api/demo/reset-scenario", map[string]any{"preset": "sunny_saturday"}).AssertOK()
	assertOverride(t, client, 0, "CLEAR", 1)
	provider.AssertNothingSent()
}

func TestFailedResetKeepsWeatherMode(t *testing.T) {
	client := newWeatherClient(t, nil)
	fakeForecast(client, forecast(3))

	resp := client.PostJSON("/api/demo/reset-scenario", map[string]any{"preset": "rainy_tuesday"})
	if resp.Status < http.StatusBadRequest {
		t.Fatalf("expected the reset to fail without the croissant, got %d", resp.Status)
	}

	if got := getWeather(t, client, weatherPath); got.Source != "open-meteo" {
		t.Fatalf("expected the weather mode to stay live, got %+v", got)
	}
}
