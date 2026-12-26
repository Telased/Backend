package democlocks

import (
	"time"

	"go.laravel.com/date"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
)

const (
	modeLive      = "live"
	modeSimulated = "simulated"
	timeLayout    = "15:04"
)

type Input struct {
	Mode string `json:"mode"`
	Time string `json:"time"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Mode, rule.Required, rule.In(modeLive, modeSimulated)),
		rule.Field(&f.Time, rule.When(f.Mode == modeSimulated, rule.Required), rule.DateFormat(timeLayout)),
	)
}

func Update(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	if input.Mode == modeLive {
		err = actions.ResetStoreClock(r)
	} else {
		err = simulate(r, input.Time)
	}
	if err != nil {
		return web.Fail(err)
	}

	now, _, err := actions.JakartaNow(r)
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{"mode": input.Mode, "store_time": now.Format(time.RFC3339)})
}

func simulate(r *web.Request, text string) error {
	_, loc, err := actions.JakartaNow(r)
	if err != nil {
		return err
	}
	clock, err := time.Parse(timeLayout, text)
	if err != nil {
		return err
	}

	today := date.Now(r).In(loc)
	return actions.SetStoreClock(r, time.Date(today.Year(), today.Month(), today.Day(), clock.Hour(), clock.Minute(), 0, 0, loc))
}
