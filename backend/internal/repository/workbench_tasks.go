package repository

import (
	"strings"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
)

var taskListColumns = []string{"id", "project_id", "type", "workbench_kind", "status", "stage", "media_stage", "media_recovery_json", "progress", "prompt", "operation", "provider", "model", "input_json", "result_json", "error", "billing_order_id", "provider_request_id", "provider_cancel_status", "provider_cancel_error", "provider_cancel_attempts", "provider_cancel_requested_at", "provider_cancelled_at", "provider_cancel_next_check_at", "attempts", "started_at", "completed_at", "created_at", "updated_at", "agent_run_id", "generation_id", "approval_id", "authorized_charge_microcredits", "execution_diagnostic_json", "cancellation_source", "cancellation_actor_id", "cancellation_requested_at"}

// 活跃列表与历史分页使用一致的用户、项目和任务类别约束。旧任务仅凭工作台来源且类型相符时入选。
func (r *Repository) workbenchTaskQuery(userID, projectID, kind string) *gorm.DB {
	query := r.db.Model(&model.Task{}).Where("user_id = ?", userID)
	if id := strings.TrimSpace(projectID); id != "" {
		query = query.Where("project_id = ?", id)
	}
	if kind == "" {
		return query
	}
	query = query.Where("type = ?", "canvas_"+kind)
	if r.db.Dialector.Name() == "postgres" {
		return query.Where("workbench_kind = ? OR (NULLIF(input_json, '')::jsonb -> 'metadata' ->> 'source' = ? AND NULLIF(input_json, '')::jsonb -> 'metadata' ->> 'workbenchKind' = ?)", kind, "workbench", kind)
	}
	return query.Where("workbench_kind = ? OR (json_extract(NULLIF(input_json, ''), '$.metadata.source') = ? AND json_extract(NULLIF(input_json, ''), '$.metadata.workbenchKind') = ?)", kind, "workbench", kind)
}

// TasksWithWorkbenchKindPage 只统计明确终态，避免将 text_replay 等仍在执行的任务计入可删除历史。
func (r *Repository) TasksWithWorkbenchKindPage(userID string, page int, pageSize int, projectID string, workbenchKind string) ([]model.Task, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	query := r.workbenchTaskQuery(userID, projectID, workbenchKind).
		Where("status IN ?", []model.TaskStatus{model.TaskStatusSucceeded, model.TaskStatusFailed, model.TaskStatusCancelled})
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if int64(page-1) > total/int64(pageSize) {
		return []model.Task{}, total, nil
	}
	var tasks []model.Task
	err := query.Select(taskListColumns).Order("created_at desc, id desc").Offset((page - 1) * pageSize).Limit(pageSize).Find(&tasks).Error
	return tasks, total, err
}
