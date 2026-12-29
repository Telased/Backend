package demoweathers

import (
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/weather"
)

type Input struct {
	Mode weather.Mode `json:"mode"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Mode, rule.Required, rule.In(weather.ModeLive, weather.ModeHeavyRain, weather.ModeSunny)),
	)
}

func Update(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	if err := weather.SetMode(r, input.Mode); err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"mode": input.Mode})
}
