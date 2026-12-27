package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/ai"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/actions"
	"app/models"
	"app/services"
)

const (
	maxHoursAhead        = 24
	defaultLookbackHours = 3
	defaultMinMarginPct  = 60
	maxReasoningLength   = 1000

	auditTimeout = 5 * time.Second
)

var errToolFailed = errors.New("Tool gagal karena masalah internal. Coba lagi atau lanjutkan dengan data yang ada.")

type expiringBatchesInput struct {
	HoursAhead *int `json:"hours_ahead,omitempty" description:"How many hours ahead to look, from 1 to 24. Defaults to the store's analysis window."`
}

type expiringBatchesOutput struct {
	AnalyzedBatch analyzedBatch   `json:"analyzed_batch"`
	OtherBatches  []expiringBatch `json:"other_batches"`
}

type analyzedBatch struct {
	BatchID         int64                  `json:"batch_id"`
	SKUID           int64                  `json:"sku_id"`
	Name            string                 `json:"name"`
	RemainingQty    int64                  `json:"remaining_qty"`
	BasePriceRp     float64                `json:"base_price_rp"`
	PackagingCostRp float64                `json:"packaging_cost_rp"`
	ExpiresAt       string                 `json:"expires_at"`
	HoursLeft       float64                `json:"hours_left"`
	Status          models.StatusInventory `json:"status"`
}

type expiringBatch struct {
	BatchID         int64   `json:"batch_id"`
	SKUID           int64   `json:"sku_id"`
	Name            string  `json:"name"`
	RemainingQty    int64   `json:"remaining_qty"`
	BasePriceRp     float64 `json:"base_price_rp"`
	PackagingCostRp float64 `json:"packaging_cost_rp"`
	COGSAtRiskRp    float64 `json:"cogs_at_risk_rp"`
	HoursLeft       float64 `json:"hours_left"`
}

type salesVelocityInput struct {
	SKUID         int64 `json:"sku_id" description:"The product's sku_id, as returned by get_expiring_batches. Not a batch_id."`
	LookbackHours *int  `json:"lookback_hours,omitempty" description:"How many of the latest hours to measure, from 1 to 12. Defaults to 3."`
}

type weatherOutput struct {
	Description       string  `json:"description"`
	PrecipitationMM   float64 `json:"precipitation_mm"`
	TempC             float64 `json:"temp_c"`
	TrafficMultiplier float64 `json:"traffic_multiplier"`
	WeatherStatus     string  `json:"weather_status"`
}

type pairingsInput struct {
	Category     string   `json:"category" description:"The menu category to search: beverages or pastry."`
	MinMarginPct *float64 `json:"min_margin_pct,omitempty" description:"The lowest gross margin to include, in percent, such as 60 for 60%. Defaults to 60."`
}

type pairingsOutput struct {
	Pairings []pairing `json:"pairings"`
}

type pairing struct {
	SKUID          int64   `json:"sku_id"`
	Name           string  `json:"name"`
	BasePriceRp    float64 `json:"base_price_rp"`
	GrossMarginPct float64 `json:"gross_margin_pct"`
}

// Offer is exported because the framework leaves the fields of an unexported embedded struct out of a tool's schema.
type Offer struct {
	StrategyType  string  `json:"strategy_type" description:"BUNDLE (sold together with another product) or MARKDOWN (a lower price)."`
	ProposedPrice float64 `json:"proposed_price" description:"The promo price in rupiah, such as 24000. For a BUNDLE, the price of both products together. The discount limit applies to the base price (combined for a BUNDLE)."`
	PairedSKUID   *int64  `json:"paired_sku_id,omitempty" description:"Required for a BUNDLE: the sku_id of the other product, from get_high_margin_pairings. Leave it out for a MARKDOWN."`
}

type simulationOutput struct {
	DiscountPct           float64 `json:"discount_pct"`
	OrganicUnits          int64   `json:"organic_units"`
	ProjectedUnitsCleared int64   `json:"projected_units_cleared"`
	ProjectedWasteUnits   int64   `json:"projected_waste_units"`
	ZeroActionNetRp       float64 `json:"zero_action_net_rp"`
	NetMarginRecoveryRp   float64 `json:"net_margin_recovery_rp"`
	BlendedMarginPct      float64 `json:"blended_margin_pct"`
	HoldRequired          bool    `json:"hold_required"`
}

type stageInput struct {
	ReasoningSummary string        `json:"reasoning_summary" description:"Why these options fit the sales and weather data, for the manager to read. At most 1000 characters."`
	Options          []stageOption `json:"options" description:"2 to 5 different options, with the recommended one first."`
}

type stageOption struct {
	Offer
	Title        string `json:"title" description:"A short promo name, at most 150 characters."`
	PromoMessage string `json:"promo_message,omitempty" description:"The message for customers, at most 500 characters."`
}

type holdInput struct {
	ReasoningSummary string `json:"reasoning_summary" description:"Why the regular price should stay, for the manager to read. At most 1000 characters."`
}

type decisionOutput struct {
	Status models.StatusAction `json:"status"`
}

type toolFunc[In, Out any] = func(context.Context, In) (Out, error)

type clearance struct {
	planID  int64
	batchID int64
}

// clearanceTools returns the only actions the agent has: reading, simulating, and deciding planID, which must belong to batchID.
func clearanceTools(planID, batchID int64) []ai.Tool {
	c := clearance{planID: planID, batchID: batchID}

	return []ai.Tool{
		auditedTool(planID, "get_expiring_batches",
			"Show the batch this analysis decides on as analyzed_batch, whatever its status, and the other active batches that expire soon as other_batches. The others are context only.",
			c.expiringBatches),
		auditedTool(planID, "get_sales_velocity",
			"Compare a product's sales in the latest hours with the same hours in past weeks. Rates are units per hour. A velocity_ratio of 1 or more means it sells at least as fast as usual; with sample_days 0 there is no history and the ratio is a neutral 1.",
			salesVelocity),
		auditedTool(planID, "get_weather_context",
			"Get the current weather at the store. traffic_multiplier is the expected share of normal visitors, such as 0.55 in heavy rain. When weather_status is UNAVAILABLE the weather is unknown, so ignore the other values.",
			currentWeather),
		auditedTool(planID, "get_high_margin_pairings",
			"List other products to bundle with the analyzed product, highest gross margin first. Use a result's sku_id as paired_sku_id.",
			c.highMarginPairings),
		auditedTool(planID, "simulate_pricing_plan",
			"Project the result of one offer for the analyzed batch, without saving anything. net_margin_recovery_rp is the gain in rupiah over doing nothing. When hold_required is true, staging is refused and the price must be held. A rejected offer returns every problem to fix.",
			c.simulate),
		// StagePlan and HoldFullPrice log their own success, in the transaction that saves the decision...
		newTool("stage_action_plan",
			"Submit the options for the manager's approval and finish the analysis. Nothing changes in the store until the manager approves. If it is rejected, fix every listed problem and submit again. The first option must have a positive net_margin_recovery_rp in simulate_pricing_plan. When no simulated offer has one, the batch is sold out or expired, the store is closed, or a hold is required, use hold_full_price instead.",
			auditedFailures(planID, "stage_action_plan", c.stage)),
		newTool("hold_full_price",
			"Decide to keep the regular price without a promo, and finish the analysis. Use it when the product sells well enough by itself, when no simulated offer has a positive net_margin_recovery_rp, and also when the batch is sold out or expired, or the store is closed.",
			auditedFailures(planID, "hold_full_price", c.hold)),
	}
}

func (c clearance) expiringBatches(ctx context.Context, in expiringBatchesInput) (expiringBatchesOutput, error) {
	hoursAhead := valueOr(in.HoursAhead, services.From(ctx).Store.ClearanceWindowHours)
	if hoursAhead < 1 || hoursAhead > maxHoursAhead {
		return expiringBatchesOutput{}, rejected("hours_ahead harus antara 1 dan %d.", maxHoursAhead)
	}

	batch, err := c.batch(ctx)
	if err != nil {
		return expiringBatchesOutput{}, err
	}
	now, _, err := actions.JakartaNow(ctx)
	if err != nil {
		return expiringBatchesOutput{}, err
	}
	found, err := actions.ExpiringBatches(ctx, hoursAhead)
	if err != nil {
		return expiringBatchesOutput{}, err
	}

	others := make([]expiringBatch, 0, len(found))
	for _, batch := range found {
		if batch.BatchID == c.batchID {
			continue
		}
		others = append(others, expiringBatch{
			BatchID:         batch.BatchID,
			SKUID:           batch.SKUID,
			Name:            batch.Name,
			RemainingQty:    batch.RemainingQty,
			BasePriceRp:     batch.BasePrice,
			PackagingCostRp: batch.PackagingCost,
			COGSAtRiskRp:    batch.COGSAtRiskRp,
			HoursLeft:       batch.HoursLeft,
		})
	}
	return expiringBatchesOutput{AnalyzedBatch: describeBatch(batch, now), OtherBatches: others}, nil
}

// describeBatch expects now in the store's time zone.
func describeBatch(batch *models.InventoryBatch, now time.Time) analyzedBatch {
	hoursLeft := max(0, batch.ExpiresAt.Sub(now).Hours())
	return analyzedBatch{
		BatchID:         batch.ID,
		SKUID:           batch.SKUID,
		Name:            batch.MenuItem.Name,
		RemainingQty:    batch.RemainingQty,
		BasePriceRp:     batch.MenuItem.BasePrice.Float64(),
		PackagingCostRp: batch.MenuItem.PackagingCost.Float64(),
		ExpiresAt:       batch.ExpiresAt.In(now.Location()).Format(time.RFC3339),
		HoursLeft:       math.Round(hoursLeft*100) / 100,
		Status:          batch.Status,
	}
}

func salesVelocity(ctx context.Context, in salesVelocityInput) (actions.Velocity, error) {
	lookbackHours := valueOr(in.LookbackHours, defaultLookbackHours)
	if lookbackHours < 1 || lookbackHours > actions.MaxLookbackHours {
		return actions.Velocity{}, rejected("lookback_hours harus antara 1 dan %d.", actions.MaxLookbackHours)
	}

	// An unknown product would otherwise look like one that sells at its usual pace...
	_, err := model.Find[models.MenuItem](ctx, in.SKUID)
	if db.IsNotFound(err) {
		return actions.Velocity{}, rejected("sku_id tidak ditemukan.")
	}
	if err != nil {
		return actions.Velocity{}, fmt.Errorf("find menu_item %d: %w", in.SKUID, err)
	}

	return actions.SalesVelocity(ctx, in.SKUID, lookbackHours)
}

func currentWeather(ctx context.Context, _ struct{}) (weatherOutput, error) {
	current := services.From(ctx).Weather.Current(ctx)
	return weatherOutput{
		Description:       current.Description,
		PrecipitationMM:   current.PrecipitationMM,
		TempC:             current.TempC,
		TrafficMultiplier: current.TrafficMultiplier,
		WeatherStatus:     current.WeatherStatus,
	}, nil
}

func (c clearance) highMarginPairings(ctx context.Context, in pairingsInput) (pairingsOutput, error) {
	category := strings.ToLower(strings.TrimSpace(in.Category))
	switch models.MenuCategory(category) {
	case models.CategoryBeverages, models.CategoryPastry:
	default:
		return pairingsOutput{}, rejected("category harus %s atau %s.", models.CategoryBeverages, models.CategoryPastry)
	}

	batch, err := c.batch(ctx)
	if err != nil {
		return pairingsOutput{}, err
	}
	found, err := actions.HighMarginPairings(ctx, category, valueOr(in.MinMarginPct, defaultMinMarginPct))
	if err != nil {
		return pairingsOutput{}, err
	}

	pairings := make([]pairing, 0, len(found))
	for _, item := range found {
		if item.SKUID == batch.SKUID {
			continue
		}
		pairings = append(pairings, pairing{
			SKUID:          item.SKUID,
			Name:           item.Name,
			BasePriceRp:    item.BasePrice,
			GrossMarginPct: item.GrossMarginPct,
		})
	}
	return pairingsOutput{Pairings: pairings}, nil
}

func (c clearance) simulate(ctx context.Context, in Offer) (simulationOutput, error) {
	batch, err := c.batch(ctx)
	if err != nil {
		return simulationOutput{}, err
	}

	now, _, err := actions.JakartaNow(ctx)
	if err != nil {
		return simulationOutput{}, err
	}
	if problems := actions.SellingProblems(now, batch); len(problems) > 0 {
		return simulationOutput{}, &actions.GuardrailError{Messages: problems}
	}

	option := in.planOption()
	payload := map[string]any{"strategy_type": option.StrategyType, "proposed_price": option.ProposedPrice}
	if option.PairedSKUID != nil {
		payload["paired_sku_id"] = *option.PairedSKUID
	}
	problems, err := actions.ValidateGuardrails(ctx, batch, payload)
	if err != nil {
		return simulationOutput{}, err
	}
	if len(problems) > 0 {
		return simulationOutput{}, &actions.GuardrailError{Messages: problems}
	}

	demand, err := forecast(ctx, batch)
	if err != nil {
		return simulationOutput{}, err
	}
	projection, err := actions.SimulatePricing(ctx, batch, option, demand)
	if err != nil {
		return simulationOutput{}, err
	}

	return simulationOutput{
		DiscountPct:           projection.DiscountPct,
		OrganicUnits:          projection.OrganicUnits,
		ProjectedUnitsCleared: projection.ProjectedUnitsCleared,
		ProjectedWasteUnits:   projection.ProjectedWasteUnits,
		ZeroActionNetRp:       projection.ZeroActionNetRp,
		NetMarginRecoveryRp:   projection.NetMarginRecoveryRp,
		BlendedMarginPct:      projection.BlendedMarginPct,
		HoldRequired:          demand.ShouldHold(batch.RemainingQty),
	}, nil
}

func (c clearance) stage(ctx context.Context, in stageInput) (decisionOutput, error) {
	reasoning, err := cleanReasoning(in.ReasoningSummary)
	if err != nil {
		return decisionOutput{}, err
	}

	batch, err := c.batch(ctx)
	if err != nil {
		return decisionOutput{}, err
	}
	demand, err := forecast(ctx, batch)
	if err != nil {
		return decisionOutput{}, err
	}

	options := make([]actions.PlanOption, len(in.Options))
	for i, option := range in.Options {
		options[i] = option.planOption()
		options[i].Title = option.Title
		options[i].PromoMessage = option.PromoMessage
	}

	plan, err := actions.StagePlan(ctx, actions.StageInput{
		PlanID:    c.planID,
		BatchID:   c.batchID,
		Reasoning: reasoning,
		Options:   options,
		Demand:    demand,
	})
	if err != nil {
		return decisionOutput{}, err
	}
	return decisionOutput{Status: plan.Status}, nil
}

func (c clearance) hold(ctx context.Context, in holdInput) (decisionOutput, error) {
	reasoning, err := cleanReasoning(in.ReasoningSummary)
	if err != nil {
		return decisionOutput{}, err
	}

	batch, err := c.batch(ctx)
	if err != nil {
		return decisionOutput{}, err
	}
	demand, err := forecast(ctx, batch)
	if err != nil {
		return decisionOutput{}, err
	}

	plan, err := actions.HoldFullPrice(ctx, c.planID, c.batchID, reasoning, demand)
	if err != nil {
		return decisionOutput{}, err
	}
	return decisionOutput{Status: plan.Status}, nil
}

func (c clearance) batch(ctx context.Context) (*models.InventoryBatch, error) {
	batch, err := model.Query[models.InventoryBatch]().
		With("menu_item").
		WhereEq("id", c.batchID).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("find batch %d: %w", c.batchID, err)
	}
	return &batch, nil
}

func forecast(ctx context.Context, batch *models.InventoryBatch) (actions.Demand, error) {
	return actions.ForecastDemand(ctx, batch, services.From(ctx).Weather.Current(ctx))
}

func (o Offer) planOption() actions.PlanOption {
	return actions.PlanOption{
		StrategyType:  strings.ToUpper(strings.TrimSpace(o.StrategyType)),
		ProposedPrice: o.ProposedPrice,
		PairedSKUID:   o.PairedSKUID,
	}
}

func cleanReasoning(text string) (string, error) {
	reasoning := strings.TrimSpace(text)
	if reasoning == "" {
		return "", rejected("reasoning_summary wajib diisi.")
	}
	if utf8.RuneCountInString(reasoning) > maxReasoningLength {
		return "", rejected("reasoning_summary maksimal %d karakter.", maxReasoningLength)
	}
	return reasoning, nil
}

func rejected(format string, args ...any) error {
	return &actions.GuardrailError{Messages: []string{fmt.Sprintf(format, args...)}}
}

func valueOr[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}

func auditedTool[In, Out any](planID int64, name, description string, fn toolFunc[In, Out]) ai.Tool {
	return newTool(name, description, audited(planID, name, fn))
}

// newTool accepts null for optional arguments, which strict providers make the model send instead of leaving them out.
func newTool[In, Out any](name, description string, fn toolFunc[In, Out]) ai.Tool {
	tool := ai.Function(name, description, fn)
	schema := tool.Spec().Schema
	allowNullForOptional(schema.Raw)
	return tool.WithSchema(schema)
}

func allowNullForOptional(node map[string]any) {
	required, _ := node["required"].([]string)
	properties, _ := node["properties"].(map[string]any)
	for name, value := range properties {
		property, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if kind, ok := property["type"].(string); ok && !slices.Contains(required, name) {
			property["type"] = []any{kind, "null"}
		}
		allowNullForOptional(property)
	}
	if items, ok := node["items"].(map[string]any); ok {
		allowNullForOptional(items)
	}
}

// audited logs every call of fn, and fails calls that can't be logged.
func audited[In, Out any](planID int64, name string, fn toolFunc[In, Out]) toolFunc[In, Out] {
	call := auditedFailures(planID, name, fn)
	return func(ctx context.Context, in In) (Out, error) {
		out, err := call(ctx, in)
		if err != nil {
			return out, err
		}
		if err := logCall(ctx, planID, name, in, out); err != nil {
			slog.ErrorContext(ctx, "An agent tool call couldn't be audited.", "tool", name, "plan_id", planID, "error", err)
			var none Out
			return none, errToolFailed
		}
		return out, nil
	}
}

// auditedFailures logs only failed calls of fn, which must log its own success.
func auditedFailures[In, Out any](planID int64, name string, fn toolFunc[In, Out]) toolFunc[In, Out] {
	return func(ctx context.Context, in In) (Out, error) {
		out, err := recovered(ctx, in, fn)
		if err == nil {
			return out, nil
		}

		shown := shownError(err)
		if shown == errToolFailed {
			slog.ErrorContext(ctx, "An agent tool failed.", "tool", name, "plan_id", planID, "error", err)
		}
		if logErr := logCall(ctx, planID, name, in, map[string]any{"error": shown.Error()}); logErr != nil {
			slog.ErrorContext(ctx, "An agent tool call couldn't be audited.", "tool", name, "plan_id", planID, "error", logErr)
			shown = errToolFailed
		}
		return out, shown
	}
}

// recovered turns a panic into an error, because the framework would show the panic to the model without an audit log.
func recovered[In, Out any](ctx context.Context, in In, fn toolFunc[In, Out]) (out Out, err error) {
	defer func() {
		if reason := recover(); reason != nil {
			err = fmt.Errorf("panic: %v", reason)
		}
	}()
	return fn(ctx, in)
}

func shownError(err error) error {
	if guardrail, ok := errors.AsType[*actions.GuardrailError](err); ok {
		return guardrail
	}
	if errors.Is(err, actions.ErrPlanNotAnalyzing) {
		return actions.ErrPlanNotAnalyzing
	}
	return errToolFailed
}

func logCall(ctx context.Context, planID int64, name string, in, out any) error {
	toolInput, err := jsonObject(in)
	if err != nil {
		return err
	}
	toolOutput, err := jsonObject(out)
	if err != nil {
		return err
	}

	// A run that is canceled or times out during a call still leaves its log...
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()

	return model.Create(ctx, &models.ExecutionAuditLog{
		PlanID:     &planID,
		ActorType:  models.ActorAgent,
		ActionName: name,
		ToolInput:  toolInput,
		ToolOutput: toolOutput,
	})
}

func jsonObject(value any) (*db.JSON[map[string]any], error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode %T: %w", value, err)
	}
	var object map[string]any
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, fmt.Errorf("decode %T: %w", value, err)
	}
	stored := db.NewJSON(object)
	return &stored, nil
}
