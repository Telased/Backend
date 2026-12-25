package agentruns

import (
	"errors"
	"net/http"

	"go.laravel.com/web"

	"app/actions"
	"app/jobs"
)

func Store(r *web.Request) *web.Response {
	planIDs, err := jobs.DispatchClearance(r)
	if errors.Is(err, actions.ErrStoreClosed) {
		return web.JSON(map[string]any{"message": err.Error()}).WithStatus(http.StatusConflict)
	}
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"plan_ids": planIDs}).WithStatus(http.StatusAccepted)
}
