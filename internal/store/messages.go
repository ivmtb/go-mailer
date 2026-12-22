package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	StatusQueued     = "queued"
	StatusSending    = "sending"
	StatusDeferred   = "deferred"
	StatusSent       = "sent"
	StatusFailed     = "failed"
	StatusSuppressed = "suppressed"
)

type Message struct {
	ID         int64
	MessageID  string
	APIKeyID   int64
	APIKeyName string
	Source     string
	ClientIP   string
	MailFrom   string
	Subject    string
	Size       int
	Raw        []byte
	CreatedAt  time.Time
}

type Delivery struct {
	ID            int64
	MessageID     int64
	Rcpt          string
	Status        string
	Attempts      int
	NextAttemptAt time.Time
	LastCode      int
	LastError     string
	Via           string
	CreatedAt     time.Time
	UpdatedAt     time.Time

	// Joined from messages for listings.
	MailFrom   string
	Subject    string
	Source     string
	APIKeyName string
}

type Event struct {
	ID         int64
	TS         time.Time
	Level      string
	Kind       string
	MessageID  int64
	DeliveryID int64
	IP         string
	Text       string
}

// CreateMessage stores a message and one queued delivery per recipient.
// Recipients listed in suppressed are recorded with the suppressed status.
func (s *Store) CreateMessage(ctx context.Context, m *Message, rcpts []string, suppressed map[string]bool) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO messages (message_id, api_key_id, api_key_name, source, client_ip, mail_from, subject, size, raw, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, m.MessageID, m.APIKeyID, m.APIKeyName, m.Source, m.ClientIP, m.MailFrom, m.Subject, len(m.Raw), m.Raw, t)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	for _, r := range rcpts {
		status, msg := StatusQueued, ""
		if suppressed[strings.ToLower(r)] {
			status, msg = StatusSuppressed, "recipient is on the suppression list"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO deliveries (message_id, rcpt, status, next_attempt_at, last_error, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?)`, id, r, status, t, msg, t, t); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (s *Store) GetMessage(ctx context.Context, id int64) (*Message, error) {
	var m Message
	var c int64
	err := s.db.QueryRowContext(ctx, `SELECT id, message_id, api_key_id, api_key_name, source, client_ip, mail_from, subject, size, raw, created_at
		FROM messages WHERE id = ?`, id).Scan(&m.ID, &m.MessageID, &m.APIKeyID, &m.APIKeyName, &m.Source, &m.ClientIP, &m.MailFrom, &m.Subject, &m.Size, &m.Raw, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	m.CreatedAt = time.Unix(c, 0)
	return &m, err
}

// ResetInFlight moves deliveries left in "sending" (after a crash) back to deferred.
func (s *Store) ResetInFlight(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE deliveries SET status = 'deferred', updated_at = ? WHERE status = 'sending'`, now())
	return err
}

// ClaimDue atomically picks the next due delivery and marks it as sending.
func (s *Store) ClaimDue(ctx context.Context) (*Delivery, error) {
	t := now()
	var d Delivery
	err := s.db.QueryRowContext(ctx, `UPDATE deliveries SET status = 'sending', updated_at = ?
		WHERE id = (SELECT id FROM deliveries WHERE status IN ('queued','deferred') AND next_attempt_at <= ? ORDER BY next_attempt_at, id LIMIT 1)
		RETURNING id, message_id, rcpt, attempts`, t, t).Scan(&d.ID, &d.MessageID, &d.Rcpt, &d.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.Status = StatusSending
	return &d, nil
}

// FinishDelivery records the result of a delivery attempt.
func (s *Store) FinishDelivery(ctx context.Context, id int64, status string, attempts int, next time.Time, code int, errText, via string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE deliveries SET status=?, attempts=?, next_attempt_at=?, last_code=?, last_error=?, via=?, updated_at=? WHERE id=?`,
		status, attempts, next.Unix(), code, errText, via, now(), id)
	return err
}

// DropBodyIfDone clears the stored body once every delivery of a message is final.
func (s *Store) DropBodyIfDone(ctx context.Context, messageID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE messages SET raw = NULL WHERE id = ? AND NOT EXISTS
		(SELECT 1 FROM deliveries WHERE message_id = ? AND status IN ('queued','deferred','sending'))`, messageID, messageID)
	return err
}

// RetryDelivery re-queues a failed or deferred delivery immediately.
func (s *Store) RetryDelivery(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE deliveries SET status='queued', next_attempt_at=?, updated_at=? WHERE id=?
		AND status IN ('failed','deferred') AND (SELECT raw FROM messages WHERE messages.id = deliveries.message_id) IS NOT NULL`, now(), now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("delivery cannot be retried (not failed/deferred, or message body was already purged)")
	}
	return nil
}

type DeliveryFilter struct {
	Status string
	KeyID  int64
	Query  string
	Limit  int
	Offset int
}

func (s *Store) ListDeliveries(ctx context.Context, f DeliveryFilter) ([]*Delivery, int, error) {
	where := []string{"1=1"}
	var args []any
	if f.Status != "" {
		where = append(where, "d.status = ?")
		args = append(args, f.Status)
	}
	if f.KeyID > 0 {
		where = append(where, "m.api_key_id = ?")
		args = append(args, f.KeyID)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "(d.rcpt LIKE ? OR m.mail_from LIKE ? OR m.subject LIKE ? OR m.api_key_name LIKE ? OR m.message_id LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like, like, like, like)
	}
	w := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deliveries d JOIN messages m ON m.id = d.message_id WHERE `+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT d.id, d.message_id, d.rcpt, d.status, d.attempts, d.next_attempt_at, d.last_code, d.last_error, d.via,
		d.created_at, d.updated_at, m.mail_from, m.subject, m.source, m.api_key_name
		FROM deliveries d JOIN messages m ON m.id = d.message_id WHERE `+w+` ORDER BY d.id DESC LIMIT ? OFFSET ?`,
		append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Delivery
	for rows.Next() {
		var d Delivery
		var next, c, u int64
		if err := rows.Scan(&d.ID, &d.MessageID, &d.Rcpt, &d.Status, &d.Attempts, &next, &d.LastCode, &d.LastError, &d.Via,
			&c, &u, &d.MailFrom, &d.Subject, &d.Source, &d.APIKeyName); err != nil {
			return nil, 0, err
		}
		d.NextAttemptAt, d.CreatedAt, d.UpdatedAt = time.Unix(next, 0), time.Unix(c, 0), time.Unix(u, 0)
		out = append(out, &d)
	}
	return out, total, rows.Err()
}

func (s *Store) DeliveriesForMessage(ctx context.Context, messageID int64) ([]*Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, rcpt, status, attempts, next_attempt_at, last_code, last_error, via, created_at, updated_at
		FROM deliveries WHERE message_id = ? ORDER BY id`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Delivery
	for rows.Next() {
		d := Delivery{MessageID: messageID}
		var next, c, u int64
		if err := rows.Scan(&d.ID, &d.Rcpt, &d.Status, &d.Attempts, &next, &d.LastCode, &d.LastError, &d.Via, &c, &u); err != nil {
			return nil, err
		}
		d.NextAttemptAt, d.CreatedAt, d.UpdatedAt = time.Unix(next, 0), time.Unix(c, 0), time.Unix(u, 0)
		out = append(out, &d)
	}
	return out, rows.Err()
}

func (s *Store) GetDelivery(ctx context.Context, id int64) (*Delivery, error) {
	var d Delivery
	err := s.db.QueryRowContext(ctx, `SELECT id, message_id, rcpt, status FROM deliveries WHERE id = ?`, id).Scan(&d.ID, &d.MessageID, &d.Rcpt, &d.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

type Stats struct {
	Sent24h, Failed24h, Deferred, Queued, Suppressed24h int
	Messages24h                                         int
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	since := time.Now().Add(-24 * time.Hour).Unix()
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN status='sent' AND updated_at >= ? THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='failed' AND updated_at >= ? THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='deferred' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status IN ('queued','sending') THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='suppressed' AND created_at >= ? THEN 1 ELSE 0 END),0)
		FROM deliveries`, since, since, since).Scan(&st.Sent24h, &st.Failed24h, &st.Deferred, &st.Queued, &st.Suppressed24h)
	if err != nil {
		return st, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE created_at >= ?`, since).Scan(&st.Messages24h)
	return st, err
}

// ---------------------------------------------------------------- events

func (s *Store) AddEvent(ctx context.Context, e Event) {
	if e.Level == "" {
		e.Level = "info"
	}
	_, _ = s.db.ExecContext(ctx, `INSERT INTO events (ts, level, kind, message_id, delivery_id, ip, text) VALUES (?,?,?,?,?,?,?)`,
		now(), e.Level, e.Kind, e.MessageID, e.DeliveryID, e.IP, e.Text)
}

type EventFilter struct {
	MessageID int64
	Level     string
	Query     string
	Limit     int
	Offset    int
}

func (s *Store) ListEvents(ctx context.Context, f EventFilter) ([]*Event, error) {
	where := []string{"1=1"}
	var args []any
	if f.MessageID > 0 {
		where = append(where, "message_id = ?")
		args = append(args, f.MessageID)
	}
	if f.Level != "" {
		where = append(where, "level = ?")
		args = append(args, f.Level)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "(text LIKE ? OR ip LIKE ? OR kind LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like, like)
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	order := "DESC"
	if f.MessageID > 0 {
		order = "ASC"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ts, level, kind, message_id, delivery_id, ip, text FROM events WHERE `+
		strings.Join(where, " AND ")+` ORDER BY id `+order+` LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Event
	for rows.Next() {
		var e Event
		var ts int64
		if err := rows.Scan(&e.ID, &ts, &e.Level, &e.Kind, &e.MessageID, &e.DeliveryID, &e.IP, &e.Text); err != nil {
			return nil, err
		}
		e.TS = time.Unix(ts, 0)
		out = append(out, &e)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- dashboard data

type DayVolume struct {
	Day       time.Time
	Delivered int
	Failed    int
	Pending   int
}

// DailyVolume returns per-day delivery counts (by creation day, server local
// time) for the last n days, oldest first, including empty days.
func (s *Store) DailyVolume(ctx context.Context, n int) ([]DayVolume, error) {
	start := time.Now().AddDate(0, 0, -(n - 1))
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.Local)
	rows, err := s.db.QueryContext(ctx, `SELECT created_at, status FROM deliveries WHERE created_at >= ?`, start.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DayVolume, n)
	for i := range out {
		out[i].Day = start.AddDate(0, 0, i)
	}
	for rows.Next() {
		var ts int64
		var status string
		if err := rows.Scan(&ts, &status); err != nil {
			return nil, err
		}
		t := time.Unix(ts, 0)
		i := int(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local).Sub(start).Hours()/24 + 0.5)
		if i < 0 || i >= n {
			continue
		}
		switch status {
		case StatusSent:
			out[i].Delivered++
		case StatusFailed, StatusSuppressed:
			out[i].Failed++
		default:
			out[i].Pending++
		}
	}
	return out, rows.Err()
}

// KeyUsage returns the number of messages each key sent since the given time.
func (s *Store) KeyUsage(ctx context.Context, since time.Time) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT api_key_id, COUNT(*) FROM messages WHERE created_at >= ? GROUP BY api_key_id`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		m[id] = n
	}
	return m, rows.Err()
}
