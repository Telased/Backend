package seeders

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/models"
)

func bakeryDemo(ctx context.Context) error {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return fmt.Errorf("load Asia/Jakarta location: %w", err)
	}
	now := time.Now().In(loc)

	menus := []struct {
		skuCode       string
		name          string
		category      models.MenuCategory
		basePrice     int64
		activePrice   int64
		unitCOGS      int64
		packagingCost int64
		isPerishable  bool
	}{
		{"PST-ALM", "Almond Croissant", models.CategoryPastry, 32000, 32000, 14000, 3000, true},
		{"PST-PAC", "Pain au Chocolat", models.CategoryPastry, 28000, 28000, 12000, 3000, true},
		{"PST-CIN", "Cinnamon Roll", models.CategoryPastry, 26000, 26000, 10500, 3000, true},
		{"BEV-LAT", "Iced Latte", models.CategoryBeverages, 32000, 32000, 9000, 2500, false},
		{"BEV-AMR", "Iced Americano", models.CategoryBeverages, 25000, 25000, 6000, 2500, false},
		{"BEV-MAT", "Matcha Latte", models.CategoryBeverages, 35000, 35000, 11000, 2500, false},
	}

	menuMap := make(map[string]models.MenuItem, len(menus))
	for _, m := range menus {
		item, _, err := model.UpdateOrCreate[models.MenuItem](ctx,
			db.Values{"sku_code": m.skuCode},
			db.Values{
				"sku_code":       m.skuCode,
				"name":           m.name,
				"category":       m.category,
				"base_price":     numeric.FromInt(m.basePrice),
				"active_price":   numeric.FromInt(m.activePrice),
				"unit_cogs":      numeric.FromInt(m.unitCOGS),
				"packaging_cost": numeric.FromInt(m.packagingCost),
				"is_perishable":  m.isPerishable,
			},
		)
		if err != nil {
			return fmt.Errorf("seed menu %s: %w", m.skuCode, err)
		}
		menuMap[m.skuCode] = item
	}

	setTime := func(t time.Time, hour, min int) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), hour, min, 0, 0, loc)
	}

	batches := []models.InventoryBatch{
		{
			SKUID:        menuMap["PST-ALM"].ID,
			InitialQty:   24,
			RemainingQty: 14,
			UnitCogs:     numeric.FromInt(14000),
			BakedAt:      setTime(now, 7, 0),
			ExpiresAt:    now.Add(6 * time.Hour),
			Status:       models.StatusActive,
		},
		{
			SKUID:        menuMap["PST-PAC"].ID,
			InitialQty:   20,
			RemainingQty: 8,
			UnitCogs:     numeric.FromInt(12000),
			BakedAt:      setTime(now, 7, 30),
			ExpiresAt:    now.Add(5 * time.Hour),
			Status:       models.StatusActive,
		},
		{
			SKUID:        menuMap["PST-CIN"].ID,
			InitialQty:   18,
			RemainingQty: 5,
			UnitCogs:     numeric.FromInt(10500),
			BakedAt:      setTime(now, 8, 0),
			ExpiresAt:    now.Add(7 * time.Hour),
			Status:       models.StatusActive,
		},
	}

	for i := range batches {
		if err := model.Create(ctx, &batches[i]); err != nil {
			return fmt.Errorf("seed batch %d: %w", i, err)
		}
	}

	startDate := setTime(now.AddDate(0, 0, -60), 0, 0)
	transactions := make([]models.PosTransaction, 0, 500)

	for day := 0; day < 60; day++ {
		date := startDate.AddDate(0, 0, day)
		wd := date.Weekday()
		isWeekend := wd == time.Saturday || wd == time.Sunday
		isRainyAfternoon := rand.IntN(100) < 30

		for hour := 7; hour <= 20; hour++ {
			weather := "CLEAR"
			weatherMultiplier := 1.0
			if isRainyAfternoon && hour >= 13 && hour <= 19 {
				weather = "HEAVY_RAIN"
				weatherMultiplier = 0.55
			}
			weekendMultiplier := 1.0
			if isWeekend {
				weekendMultiplier = 1.45
			}

			for _, menu := range menuMap {
				var baseQty int
				switch {
				case menu.Category == models.CategoryBeverages && hour >= 8 && hour <= 11:
					baseQty = 3 + rand.IntN(4)
				case menu.Category == models.CategoryPastry && hour >= 8 && hour <= 12:
					baseQty = 2 + rand.IntN(3)
				case hour >= 13 && hour <= 17:
					baseQty = 1 + rand.IntN(3)
				default:
					baseQty = rand.IntN(3)
				}

				qty := int64(math.Round(float64(baseQty) * weekendMultiplier * weatherMultiplier))
				if qty <= 0 {
					continue
				}

				w := weather
				transactions = append(transactions, models.PosTransaction{
					SKUID:            menu.ID,
					QTY:              qty,
					UnitPriceSold:    menu.BasePrice,
					PromoID:          nil,
					WeatherCondition: &w,
					SoldAt:           setTime(date, hour, rand.IntN(60)),
				})
			}
		}

		if len(transactions) >= 500 {
			if err := model.InsertMany(ctx, transactions); err != nil {
				return fmt.Errorf("insert pos_transactions chunk: %w", err)
			}
			transactions = transactions[:0]
		}
	}

	if len(transactions) > 0 {
		if err := model.InsertMany(ctx, transactions); err != nil {
			return fmt.Errorf("insert pos_transactions tail: %w", err)
		}
	}

	return nil
}
