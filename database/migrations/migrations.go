package migrations

import "go.laravel.com/db"

var All = []db.Migration{
	{Name: "0001_01_01_000000_create_users_table", Run: createUsersTable},
	{Name: "0001_01_01_000001_create_sessions_table", Run: createSessionsTable},
	{Name: "0001_01_01_000002_create_cache_table", Run: createCacheTable},
	{Name: "0001_01_01_000003_create_jobs_table", Run: createJobsTable},
	{Name: "2026_12_23_134547_create_menu_items_table", Run: createMenuItemsTable},
	{Name: "2026_12_23_134611_create_inventory_batches_table", Run: createInventoryBatchesTable},
	{Name: "2026_12_23_134643_create_agent_action_plans_table", Run: createAgentActionPlansTable},
	{Name: "2026_12_23_134701_create_active_promotions_table", Run: createActivePromotionsTable},
	{Name: "2026_12_23_134716_create_pos_transactions_table", Run: createPosTransactionsTable},
	{Name: "2026_12_23_134734_create_execution_audit_logs_table", Run: createExecutionAuditLogsTable},
	{Name: "2026_12_25_081918_add_agent_outcomes_to_action_plans", Run: addAgentOutcomesToActionPlans},
	{Name: "2026_12_31_120311_create_pos_orders_table", Run: createPosOrdersTable},
	{Name: "2026_12_31_120312_add_order_id_to_pos_transactions", Run: addOrderIDToPosTransactions},
}
