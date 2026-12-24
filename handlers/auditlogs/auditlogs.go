package auditlogs

import (
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/models"
)

type Query struct {
	ActionName string `json:"action_name"`
}

func Index(r *web.Request) *web.Response {
	var query Query
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	q := model.Query[models.ExecutionAuditLog]().
		With("plan").
		OrderByDesc("created_at").
		Limit(100)

	if query.ActionName != "" {
		q = q.WhereEq("action_name", query.ActionName)
	}

	logs, err := q.Get(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": logs})
}
