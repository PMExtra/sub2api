package repository

import (
	"context"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Project pending tasks only for the usage list. Keep usage_logs, exports,
// totals and billing deduplication exclusively for settled requests.
func (r *usageLogRepository) listPendingVideos(ctx context.Context, where string, args []any, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	const source = ` FROM (
 SELECT id,user_id,api_key_id,coalesce(account_id,0) account_id,group_id,subscription_id,amount,created_at,
 CASE WHEN task_id IS NULL THEN '' WHEN task_id LIKE 'grok-video:%' THEN task_id ELSE 'grok-video:'||task_id END request_id,
 pending->>'model' model,pending->>'original_model' requested_model,pending->>'upstream_model' upstream_model,
 pending->>'inbound_endpoint' inbound_endpoint,coalesce(pending->>'billing_mode','video') billing_mode,
 CASE WHEN subscription_id IS NULL THEN 0 ELSE 1 END billing_type,
 1 request_type,false stream,false openai_ws_mode,false native_compaction_v2,
 NULL::boolean upstream_model_mismatch,0 image_count
 FROM video_balance_holds WHERE state IN ('submitting','active')
 ) AS pending_tasks `
	query := `SELECT id,user_id,api_key_id,account_id,group_id,subscription_id,amount,created_at,request_id,
 coalesce(model,''),coalesce(requested_model,''),upstream_model,inbound_endpoint,billing_mode,billing_type,
 greatest(0,floor(extract(epoch FROM now()-created_at)))::bigint,count(*) OVER()` + source + where +
		fmt.Sprintf(" ORDER BY created_at DESC,id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	rows, err := r.sql.QueryContext(ctx, query, append(args, params.Limit(), params.Offset())...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var total int64
	logs := make([]service.UsageLog, 0)
	for rows.Next() {
		l := service.UsageLog{SettlementStatus: "pending", RequestType: service.RequestTypeSync}
		if err = rows.Scan(&l.ID, &l.UserID, &l.APIKeyID, &l.AccountID, &l.GroupID, &l.SubscriptionID, &l.FrozenAmount, &l.CreatedAt, &l.RequestID,
			&l.Model, &l.RequestedModel, &l.UpstreamModel, &l.InboundEndpoint, &l.BillingMode, &l.BillingType, &l.WaitSeconds, &total); err != nil {
			return nil, nil, err
		}
		logs = append(logs, l)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(logs) == 0 && params.Offset() > 0 {
		if err = scanSingleRow(ctx, r.sql, "SELECT count(*)"+source+where, args, &total); err != nil {
			return nil, nil, err
		}
	}
	return logs, paginationResultFromTotal(total, params), nil
}
