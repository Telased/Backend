package services

import (
	"fmt"
	"strconv"
	"strings"

	"go.laravel.com/config"
)

// Store holds the rules each store can set for itself.
type Store struct {
	MaxDiscountPct       float64
	ClearanceWindowHours int
	// ClearanceHours are the hours in WIB at which the scheduled analysis runs.
	ClearanceHours []int
}

func newStore(env *config.Env) Store {
	return Store{
		MaxDiscountPct:       env.Value("STORE_MAX_DISCOUNT_PCT", 50, discountPct),
		ClearanceWindowHours: env.Value("CLEARANCE_WINDOW_HOURS", 8, hourBetween(1, 24)),
		ClearanceHours:       env.Value("CLEARANCE_HOURS", []int{15, 17}, openingHours),
	}
}

func discountPct(text string) (float64, error) {
	pct, err := strconv.ParseFloat(text, 64)
	if err != nil || !(pct > 0 && pct < 100) {
		return 0, fmt.Errorf("isn't a percentage between 0 and 100")
	}
	return pct, nil
}

func hourBetween(low, high int) func(string) (int, error) {
	return func(text string) (int, error) {
		hours, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil || hours < low || hours > high {
			return 0, fmt.Errorf("isn't a whole number from %d to %d", low, high)
		}
		return hours, nil
	}
}

func openingHours(text string) ([]int, error) {
	// The store closes at 21:00, after which there is nothing left to analyze...
	parse := hourBetween(0, 20)
	var hours []int
	for part := range strings.SplitSeq(text, ",") {
		hour, err := parse(part)
		if err != nil {
			return nil, fmt.Errorf("isn't a comma-separated list of hours from 0 to 20")
		}
		hours = append(hours, hour)
	}
	return hours, nil
}
