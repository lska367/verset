package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const outboundWebhookColumns = `
	webhook_id, repo_id, url, secret, events_json, is_active,
	created_by_user_id, created_at, updated_at`

func scanOutboundWebhook(sc rowScanner) (*domain.OutboundWebhook, error) {
	var (
		wh        domain.OutboundWebhook
		eventsRaw string
		isActive  int
	)
	err := sc.Scan(
		&wh.WebhookID,
		&wh.RepoID,
		&wh.URL,
		&wh.Secret,
		&eventsRaw,
		&isActive,
		&wh.CreatedByUserID,
		&wh.CreatedAt,
		&wh.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	wh.IsActive = isActive == 1
	if err := unmarshalJSONSlice(eventsRaw, &wh.Events); err != nil {
		return nil, err
	}
	return &wh, nil
}

// CreateOutboundWebhook registers an outbound webhook subscription for a repository.
func (s *Store) CreateOutboundWebhook(ctx context.Context, wh *domain.OutboundWebhook) error {
	if wh == nil ||
		strings.TrimSpace(wh.WebhookID) == "" ||
		strings.TrimSpace(wh.RepoID) == "" ||
		strings.TrimSpace(wh.URL) == "" ||
		strings.TrimSpace(wh.CreatedByUserID) == "" {
		return fmt.Errorf("%w: webhook_id, repo_id, url, and created_by_user_id are required", domain.ErrInvalidInput)
	}
	eventsRaw, err := marshalJSONSlice(wh.Events)
	if err != nil {
		return err
	}
	_, err = s.w().ExecContext(ctx, `
		INSERT INTO outbound_webhooks (
			webhook_id, repo_id, url, secret, events_json, is_active,
			created_by_user_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		wh.WebhookID,
		wh.RepoID,
		wh.URL,
		wh.Secret,
		eventsRaw,
		boolToInt(wh.IsActive),
		wh.CreatedByUserID,
		wh.CreatedAt,
		wh.UpdatedAt,
	)
	return mapErr(err)
}

// GetOutboundWebhookByID fetches an outbound webhook by webhook_id.
func (s *Store) GetOutboundWebhookByID(ctx context.Context, webhookID string) (*domain.OutboundWebhook, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+outboundWebhookColumns+` FROM outbound_webhooks WHERE webhook_id = ?`, webhookID)
	return scanOutboundWebhook(row)
}

// ListOutboundWebhooksByRepo lists outbound webhooks for repoID, optionally filtering to active ones.
func (s *Store) ListOutboundWebhooksByRepo(ctx context.Context, repoID string, activeOnly bool) ([]domain.OutboundWebhook, error) {
	query := `SELECT ` + outboundWebhookColumns + ` FROM outbound_webhooks WHERE repo_id = ?`
	if activeOnly {
		query += ` AND is_active = 1`
	}
	query += ` ORDER BY webhook_id DESC`

	rows, err := s.r().QueryContext(ctx, query, repoID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.OutboundWebhook
	for rows.Next() {
		item, err := scanOutboundWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// UpdateOutboundWebhook updates mutable fields of an outbound webhook subscription.
func (s *Store) UpdateOutboundWebhook(ctx context.Context, wh *domain.OutboundWebhook) error {
	if wh == nil || strings.TrimSpace(wh.WebhookID) == "" || strings.TrimSpace(wh.URL) == "" {
		return fmt.Errorf("%w: webhook_id and url are required", domain.ErrInvalidInput)
	}
	eventsRaw, err := marshalJSONSlice(wh.Events)
	if err != nil {
		return err
	}
	updatedAt := wh.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE outbound_webhooks SET
			url = ?,
			secret = ?,
			events_json = ?,
			is_active = ?,
			updated_at = ?
		WHERE webhook_id = ?`,
		wh.URL,
		wh.Secret,
		eventsRaw,
		boolToInt(wh.IsActive),
		updatedAt,
		wh.WebhookID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// DeleteOutboundWebhook removes an outbound webhook subscription and cascades its delivery logs.
func (s *Store) DeleteOutboundWebhook(ctx context.Context, webhookID string) error {
	if strings.TrimSpace(webhookID) == "" {
		return fmt.Errorf("%w: webhook_id is required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `DELETE FROM outbound_webhooks WHERE webhook_id = ?`, webhookID)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

const webhookDeliveryColumns = `
	delivery_id, webhook_id, repo_id, event_type, payload_json,
	status_code, response_body, attempt_count, delivered_at, error_message, created_at`

func scanWebhookDelivery(sc rowScanner) (*domain.WebhookDelivery, error) {
	var (
		d           domain.WebhookDelivery
		deliveredAt sql.NullString
	)
	err := sc.Scan(
		&d.DeliveryID,
		&d.WebhookID,
		&d.RepoID,
		&d.EventType,
		&d.PayloadJSON,
		&d.StatusCode,
		&d.ResponseBody,
		&d.AttemptCount,
		&deliveredAt,
		&d.ErrorMessage,
		&d.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	d.DeliveredAt = strPtr(deliveredAt)
	return &d, nil
}

// CreateWebhookDelivery records a new outbound webhook delivery attempt.
func (s *Store) CreateWebhookDelivery(ctx context.Context, del *domain.WebhookDelivery) error {
	if del == nil ||
		strings.TrimSpace(del.DeliveryID) == "" ||
		strings.TrimSpace(del.WebhookID) == "" ||
		strings.TrimSpace(del.RepoID) == "" ||
		strings.TrimSpace(del.EventType) == "" {
		return fmt.Errorf("%w: delivery_id, webhook_id, repo_id, and event_type are required", domain.ErrInvalidInput)
	}
	attempts := del.AttemptCount
	if attempts < 1 {
		attempts = 1
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO webhook_deliveries (
			delivery_id, webhook_id, repo_id, event_type, payload_json,
			status_code, response_body, attempt_count, delivered_at, error_message, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		del.DeliveryID,
		del.WebhookID,
		del.RepoID,
		del.EventType,
		defaultJSONObject(del.PayloadJSON),
		del.StatusCode,
		del.ResponseBody,
		attempts,
		nullStr(del.DeliveredAt),
		del.ErrorMessage,
		del.CreatedAt,
	)
	return mapErr(err)
}

// GetWebhookDeliveryByID fetches a webhook delivery record by delivery_id.
func (s *Store) GetWebhookDeliveryByID(ctx context.Context, deliveryID string) (*domain.WebhookDelivery, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+webhookDeliveryColumns+` FROM webhook_deliveries WHERE delivery_id = ?`, deliveryID)
	return scanWebhookDelivery(row)
}

// ListWebhookDeliveries lists recent delivery attempts for webhookID newest-first.
func (s *Store) ListWebhookDeliveries(ctx context.Context, webhookID string, limit int) ([]domain.WebhookDelivery, error) {
	lim := clampLimit(limit)
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+webhookDeliveryColumns+`
		FROM webhook_deliveries
		WHERE webhook_id = ?
		ORDER BY created_at DESC, delivery_id DESC
		LIMIT ?`, webhookID, lim)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.WebhookDelivery
	for rows.Next() {
		item, err := scanWebhookDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// UpdateWebhookDelivery updates delivery status, response body, attempt count, and completion metadata.
func (s *Store) UpdateWebhookDelivery(ctx context.Context, del *domain.WebhookDelivery) error {
	if del == nil || strings.TrimSpace(del.DeliveryID) == "" {
		return fmt.Errorf("%w: delivery_id is required", domain.ErrInvalidInput)
	}
	attempts := del.AttemptCount
	if attempts < 1 {
		attempts = 1
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE webhook_deliveries SET
			status_code = ?,
			response_body = ?,
			attempt_count = ?,
			delivered_at = ?,
			error_message = ?
		WHERE delivery_id = ?`,
		del.StatusCode,
		del.ResponseBody,
		attempts,
		nullStr(del.DeliveredAt),
		del.ErrorMessage,
		del.DeliveryID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

const notificationColumns = `
	notification_id, user_id, repo_id, kind, title, body,
	target_type, target_id, is_read, read_at, created_at`

func scanNotification(sc rowScanner) (*domain.Notification, error) {
	var (
		n      domain.Notification
		repoID sql.NullString
		isRead int
		readAt sql.NullString
	)
	err := sc.Scan(
		&n.NotificationID,
		&n.UserID,
		&repoID,
		&n.Kind,
		&n.Title,
		&n.Body,
		&n.TargetType,
		&n.TargetID,
		&isRead,
		&readAt,
		&n.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	n.RepoID = strPtr(repoID)
	n.IsRead = isRead == 1
	n.ReadAt = strPtr(readAt)
	return &n, nil
}

// CreateNotification inserts a new user inbox notification.
func (s *Store) CreateNotification(ctx context.Context, n *domain.Notification) error {
	if n == nil ||
		strings.TrimSpace(n.NotificationID) == "" ||
		strings.TrimSpace(n.UserID) == "" ||
		strings.TrimSpace(n.Kind) == "" ||
		strings.TrimSpace(n.Title) == "" {
		return fmt.Errorf("%w: notification_id, user_id, kind, and title are required", domain.ErrInvalidInput)
	}
	createdAt := n.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = domain.NowUTC()
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO notifications (
			notification_id, user_id, repo_id, kind, title, body,
			target_type, target_id, is_read, read_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.NotificationID,
		n.UserID,
		nullStr(n.RepoID),
		n.Kind,
		n.Title,
		n.Body,
		n.TargetType,
		n.TargetID,
		boolToInt(n.IsRead),
		nullStr(n.ReadAt),
		createdAt,
	)
	return mapErr(err)
}

// GetNotificationByID fetches a notification by notification_id.
func (s *Store) GetNotificationByID(ctx context.Context, notificationID string) (*domain.Notification, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+notificationColumns+` FROM notifications WHERE notification_id = ?`, notificationID)
	return scanNotification(row)
}

// ListNotificationsByUser lists notifications for userID newest-first with UUIDv7 keyset pagination.
func (s *Store) ListNotificationsByUser(ctx context.Context, userID string, unreadOnly bool, cursor string, limit int) ([]domain.Notification, string, error) {
	lim := clampLimit(limit)
	clauses := []string{"user_id = ?"}
	args := []any{userID}
	if unreadOnly {
		clauses = append(clauses, "is_read = 0")
	}
	if cursor != "" {
		clauses = append(clauses, "notification_id < ?")
		args = append(args, cursor)
	}
	args = append(args, lim+1)

	query := `SELECT ` + notificationColumns + ` FROM notifications WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY notification_id DESC LIMIT ?`
	rows, err := s.r().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.Notification
	for rows.Next() {
		item, err := scanNotification(rows)
		if err != nil {
			return nil, "", err
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", mapErr(err)
	}

	nextCursor := ""
	if len(items) > lim {
		items = items[:lim]
		nextCursor = items[lim-1].NotificationID
	}
	return items, nextCursor, nil
}

// MarkNotificationRead marks a notification owned by userID as read.
func (s *Store) MarkNotificationRead(ctx context.Context, notificationID, userID, readAt string) error {
	if strings.TrimSpace(notificationID) == "" || strings.TrimSpace(userID) == "" {
		return fmt.Errorf("%w: notification_id and user_id are required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(readAt) == "" {
		readAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE notifications
		SET is_read = 1, read_at = COALESCE(read_at, ?)
		WHERE notification_id = ? AND user_id = ?`,
		readAt, notificationID, userID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// MarkAllNotificationsRead marks all unread notifications for userID as read and returns the updated count.
func (s *Store) MarkAllNotificationsRead(ctx context.Context, userID, readAt string) (int64, error) {
	if strings.TrimSpace(userID) == "" {
		return 0, fmt.Errorf("%w: user_id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(readAt) == "" {
		readAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE notifications
		SET is_read = 1, read_at = COALESCE(read_at, ?)
		WHERE user_id = ? AND is_read = 0`,
		readAt, userID,
	)
	if err != nil {
		return 0, mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sqlite: rows affected: %w", err)
	}
	return n, nil
}

// CountUnreadNotifications returns the count of unread notifications for userID.
func (s *Store) CountUnreadNotifications(ctx context.Context, userID string) (int, error) {
	var count int
	err := s.r().QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM notifications
		WHERE user_id = ? AND is_read = 0`, userID,
	).Scan(&count)
	if err != nil {
		return 0, mapErr(err)
	}
	return count, nil
}

// DeleteNotification deletes a notification owned by userID.
func (s *Store) DeleteNotification(ctx context.Context, notificationID, userID string) error {
	if strings.TrimSpace(notificationID) == "" || strings.TrimSpace(userID) == "" {
		return fmt.Errorf("%w: notification_id and user_id are required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `
		DELETE FROM notifications WHERE notification_id = ? AND user_id = ?`,
		notificationID, userID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}
