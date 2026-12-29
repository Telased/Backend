package services

import (
	"context"
	"fmt"
	"strconv"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/weather"
)

type Services struct {
	Store   Store
	Weather *weather.Client
}

func New(env *config.Env, app *laravel.App) Services {
	return Services{
		Store: newStore(env),
		Weather: weather.NewClient(
			env.String("WEATHER_BASE_URL", "https://api.open-meteo.com"),
			env.Value("STORE_LATITUDE", -6.5944, degreesWithin(90)),
			env.Value("STORE_LONGITUDE", 106.7892, degreesWithin(180)),
		),
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}

func degreesWithin(limit float64) func(string) (float64, error) {
	return func(text string) (float64, error) {
		degrees, err := strconv.ParseFloat(text, 64)
		if err != nil || !(degrees >= -limit && degrees <= limit) {
			return 0, fmt.Errorf("isn't a number from %v to %v", -limit, limit)
		}

		return degrees, nil
	}
}
