package approvalcards

import (
	"go.laravel.com/web"

	"app/actions"
)

func Index(r *web.Request) *web.Response {
	cards, err := actions.PendingApprovalCards(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": cards})
}
