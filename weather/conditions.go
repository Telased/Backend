package weather

const (
	statusOK          = "OK"
	statusUnavailable = "UNAVAILABLE"
)

type Context struct {
	ConditionCode     int     `json:"condition_code"`
	Description       string  `json:"description"`
	PrecipitationMM   float64 `json:"precipitation_mm"`
	TempC             float64 `json:"temp_c"`
	TrafficMultiplier float64 `json:"traffic_multiplier"`
	Source            string  `json:"source"`
	WeatherStatus     string  `json:"weather_status"`
}

func observed(code int, precipitationMM, tempC float64, source string) Context {
	description, multiplier := classify(code)

	return Context{
		ConditionCode:     code,
		Description:       description,
		PrecipitationMM:   precipitationMM,
		TempC:             tempC,
		TrafficMultiplier: multiplier,
		Source:            source,
		WeatherStatus:     statusOK,
	}
}

func unavailable() Context {
	return Context{
		Description:       "UNKNOWN",
		TrafficMultiplier: 1,
		Source:            "unavailable",
		WeatherStatus:     statusUnavailable,
	}
}

func classify(wmoCode int) (description string, multiplier float64) {
	switch {
	case wmoCode == 65, wmoCode == 67, wmoCode == 82, wmoCode == 95, wmoCode == 96, wmoCode == 99:
		return "HEAVY_RAIN", 0.55
	case wmoCode >= 51 && wmoCode <= 63, wmoCode == 66, wmoCode == 80, wmoCode == 81:
		return "LIGHT_RAIN", 0.80
	default:
		return "CLEAR", 1
	}
}
