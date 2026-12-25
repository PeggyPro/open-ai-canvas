package app

import (
	"errors"
	"fmt"
	"strings"

	"yingce/backend/internal/model"
)

// taskBillingCoordinator 只负责任务生命周期中的计费状态迁移和核对策略。
//
// 兑换码、充值和管理员人工核对仍属于 finance service；这里收敛的是任务
// 从排队、上游调用到终态这一条链路，避免 worker、provider 和终态协调器
// 各自决定如何退款或进入待核对。
type taskBillingCoordinator struct {
	repo taskBillingRepository
}

type taskBillingRepository interface {
	MarkBillingRunning(orderID string) error
	ReleaseBillingReservation(orderID string, reason string) error
	SettleBillingOrder(orderID string, providerRequestID string) error
	RestoreRefundedBillingOrder(orderID string, providerRequestID string) error
	RefundBillingOrder(orderID string, errorText string) error
	MarkBillingUncertain(orderID string, errorText string) error
	BillingOrder(orderID string) (*model.BillingOrder, error)
	TaskHasSuccessfulBillableCall(taskID string) (bool, error)
}

var (
	// errTaskBillingReview 表示订单状态已经不能由重试流程安全推断，必须先完成费用核对。
	errTaskBillingReview = errors.New("task billing order requires review")
)

func newTaskBillingCoordinator(repo taskBillingRepository) *taskBillingCoordinator {
	return &taskBillingCoordinator{repo: repo}
}

func (c *taskBillingCoordinator) MarkBillingRunning(orderID string) error {
	if orderID == "" {
		return nil
	}
	return c.repo.MarkBillingRunning(orderID)
}

func (c *taskBillingCoordinator) ReleaseBillingReservation(orderID string, reason string) error {
	if orderID == "" {
		return nil
	}
	return c.repo.ReleaseBillingReservation(orderID, reason)
}

func (c *taskBillingCoordinator) SettleBilling(orderID string, providerRequestID string) error {
	if orderID == "" {
		return nil
	}
	return c.repo.SettleBillingOrder(orderID, providerRequestID)
}

func (c *taskBillingCoordinator) BillingOrder(orderID string) (*model.BillingOrder, error) {
	if orderID == "" {
		return nil, nil
	}
	return c.repo.BillingOrder(orderID)
}

func (c *taskBillingCoordinator) SettleBillingWithAudioDuration(orderID string, providerRequestID string, durationMs int64) error {
	if orderID == "" {
		return nil
	}
	if repo, ok := c.repo.(interface {
		SettleBillingOrderWithAudioDuration(string, string, int64) error
	}); ok {
		return repo.SettleBillingOrderWithAudioDuration(orderID, providerRequestID, durationMs)
	}
	return c.repo.SettleBillingOrder(orderID, providerRequestID)
}

func (c *taskBillingCoordinator) RestoreRefundedBilling(orderID string, providerRequestID string) error {
	if orderID == "" {
		return nil
	}
	return c.repo.RestoreRefundedBillingOrder(orderID, providerRequestID)
}

func (c *taskBillingCoordinator) RefundBilling(orderID string, errorText string) error {
	if orderID == "" {
		return nil
	}
	return c.repo.RefundBillingOrder(orderID, truncateRunes(redactUpstreamAddress(errorText), 1000))
}

func (c *taskBillingCoordinator) MarkBillingUncertain(orderID string, errorText string) error {
	if orderID == "" {
		return nil
	}
	return c.repo.MarkBillingUncertain(orderID, truncateRunes(redactUpstreamAddress(errorText), 1000))
}

// CheckRetryEligibility 收敛失败/取消任务重试前的计费状态校验。
//
// 计费订单读取失败不能被当作“没有待核对订单”继续放行，否则重试可能重复扣费。
// 音频在出站前结算，旧预授权尚未收尾时禁止重新提交。其他任务的残留预留
// 由 RetryTaskWithBilling 锁定旧任务及订单后按上游证据决定能否退回。
func (c *taskBillingCoordinator) CheckRetryEligibility(task *model.Task) error {
	if task == nil {
		return errTaskBillingReview
	}
	orderID := strings.TrimSpace(task.BillingOrderID)
	if orderID == "" {
		return nil
	}
	order, err := c.repo.BillingOrder(orderID)
	if err != nil {
		return fmt.Errorf("读取任务计费订单失败：%w", err)
	}
	if order == nil {
		return fmt.Errorf("任务计费订单不存在：%s", orderID)
	}
	switch order.Status {
	case model.BillingStatusSettled, model.BillingStatusRefunded, model.BillingStatusReleased:
		return nil
	case model.BillingStatusReserved, model.BillingStatusRunning:
		if !taskIsAudio(task, nil) && !strings.EqualFold(strings.TrimSpace(order.Capability), "audio") {
			return nil
		}
	}
	return errTaskBillingReview
}

func (c *taskBillingCoordinator) BillingFailureRequiresReview(orderID string, taskID string, err error) bool {
	if orderID == "" {
		return false
	}
	// 上游已明确返回失败终态时，原因里的 timeout、524 等字样是上游自述，不代表本地连接中断；
	// 是否仍有成功的计费调用照常由下面的订单和调用日志检查决定。
	var terminal providerTaskTerminalError
	if !errors.As(err, &terminal) && billingFailureUncertain(err) {
		return true
	}
	order, orderErr := c.repo.BillingOrder(orderID)
	if orderErr != nil || order == nil || order.Status == model.BillingStatusUncertain {
		return true
	}
	if order.BillingMode == "image_usage" {
		var upstream providerHTTPError
		if errors.As(err, &upstream) {
			return true
		}
	}
	hasSuccessfulCall, logErr := c.repo.TaskHasSuccessfulBillableCall(taskID)
	return logErr != nil || hasSuccessfulCall
}

func billingFailureUncertain(err error) bool {
	if err == nil {
		return false
	}
	var decodeErr providerResponseDecodeError
	if errors.As(err, &decodeErr) {
		return true
	}
	var settlementErr billingSettlementError
	if errors.As(err, &settlementErr) {
		return true
	}
	if isRouteDispatchUncertain(err) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"524", "timeout", "超时", "deadline exceeded", "context canceled", "connection reset", "unexpected eof", "broken pipe", "may have been accepted", "possibly accepted", "submission unknown", "unknown upstream charge", "refreshing provider state failed", "刷新任务上游状态失败", "上游扣费未知", "提交状态未知", "上游已接受请求，但没有可恢复的任务 id", "上一次提交结果不明确", "提交状态未能独占确认"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
