package promorollbacks

import (
	"fmt"

	"go.laravel.com/web"

	"app/actions"
)

type Input struct {
	ForceAll *bool `json:"force_all"`
}

func Store(r *web.Request) *web.Response {
	input, err := r.Bind[Input]()
	if err != nil {
		return web.Fail(err)
	}

	forceAll := true
	if input.ForceAll != nil {
		forceAll = *input.ForceAll
	}

	rolledBackIDs, err := actions.RollbackPromotions(r, forceAll)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"message":               fmt.Sprintf("%d promosi berhasil di-rollback.", len(rolledBackIDs)),
		"rolled_back_promo_ids": rolledBackIDs,
	})
}
