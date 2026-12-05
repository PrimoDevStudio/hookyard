// Package store keeps endpoints, captured requests and forwarding state in
// SQLite.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/primodevstudio/hookyard/internal/signature"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db *sql.DB
}

type Endpoint struct {
	ID            int64            `json:"id"`
	Slug          string           `json:"slug"`
	Name          string           `json:"name"`
	ResponseCode  int              `json:"responseCode"`
	ResponseBody  string           `json:"responseBody"`
	ResponseType  string           `json:"responseType"`
	ResponseDelay int              `json:"responseDelayMs"`
	Signature     signature.Config `json:"signature"`
	HasSecret     bool             `json:"hasSecret"`
	RetentionDays int              `json:"retentionDays"`
	CreatedAt     time.Time        `json:"createdAt"`
	RequestCount  int64            `json:"requestCount"`
}

type Request struct {
	ID         int64            `json:"id"`
	EndpointID int64            `json:"endpointId"`
	Method     string           `json:"method"`
	Path       string           `json:"path"`
	Query      string           `json:"query"`
	Headers    http.Header      `json:"headers"`
	Body       []byte           `json:"-"`
	BodyText   string           `json:"body,omitempty"`
	BodyBase64 string           `json:"bodyBase64,omitempty"`
	Size       int              `json:"size"`
	RemoteIP   string           `json:"remoteIp"`
	Event      string           `json:"event"`
	Signature  signature.Result `json:"signature"`
	ReceivedAt time.Time        `json:"receivedAt"`
}

type Destination struct {
	ID          int64  `json:"id"`
	EndpointID  int64  `json:"endpointId"`
	URL         string `json:"url"`
	MaxAttempts int    `json:"maxAttempts"`
	EventFilter string `json:"eventFilter"` // comma-separated globs, empty = all
	Enabled     bool   `json:"enabled"`
}

type Delivery struct {
	ID            int64      `json:"id"`
	RequestID     int64      `json:"requestId"`
	DestinationID int64      `json:"destinationId"`
	URL           string     `json:"url"`
	Status        string     `json:"status"` // pending, leased, delivered, failed
	Attempts      int        `json:"attempts"`
	MaxAttempts   int        `json:"maxAttempts"`
	NextAttemptAt time.Time  `json:"nextAttemptAt"`
	LastCode      int        `json:"lastCode"`
	LastError     string     `json:"lastError"`
	LastDuration  int        `json:"lastDurationMs"`
	DeliveredAt   *time.Time `json:"deliveredAt,omitempty"`
}

func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer; a single connection avoids lock contention.
	db.SetMaxOpenConns(1)

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS endpoints (
	id INTEGER PRIMARY KEY,
	slug TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	response_code INTEGER NOT NULL DEFAULT 200,
	response_body TEXT NOT NULL DEFAULT '',
	response_type TEXT NOT NULL DEFAULT 'text/plain',
	response_delay INTEGER NOT NULL DEFAULT 0,
	signature TEXT NOT NULL DEFAULT '{}',
	secret TEXT NOT NULL DEFAULT '',
	retention_days INTEGER NOT NULL DEFAULT 7,
	created_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS requests (
	id INTEGER PRIMARY KEY,
	endpoint_id INTEGER NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
	method TEXT NOT NULL,
	path TEXT NOT NULL,
	query TEXT NOT NULL,
	headers TEXT NOT NULL,
	body BLOB,
	size INTEGER NOT NULL,
	remote_ip TEXT NOT NULL,
	event TEXT NOT NULL DEFAULT '',
	signature TEXT NOT NULL DEFAULT 'none',
	received_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS requests_endpoint ON requests(endpoint_id, id DESC);
CREATE TABLE IF NOT EXISTS destinations (
	id INTEGER PRIMARY KEY,
	endpoint_id INTEGER NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
	url TEXT NOT NULL,
	max_attempts INTEGER NOT NULL DEFAULT 8,
	event_filter TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS deliveries (
	id INTEGER PRIMARY KEY,
	request_id INTEGER NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
	destination_id INTEGER REFERENCES destinations(id) ON DELETE SET NULL,
	url TEXT NOT NULL,
	status TEXT NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL,
	next_attempt_at TIMESTAMP NOT NULL,
	lease_until TIMESTAMP,
	last_code INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	last_duration INTEGER NOT NULL DEFAULT 0,
	delivered_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS deliveries_due ON deliveries(status, next_attempt_at);
`)
	return err
}

func NewSlug() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// ---- endpoints ----

const endpointCols = `e.id, e.slug, e.name, e.response_code, e.response_body, e.response_type, e.response_delay, e.signature, e.secret, e.retention_days, e.created_at,
	(SELECT COUNT(*) FROM requests r WHERE r.endpoint_id = e.id)`

func scanEndpoint(row interface{ Scan(...any) error }) (*Endpoint, error) {
	var e Endpoint
	var sig, secret string
	err := row.Scan(&e.ID, &e.Slug, &e.Name, &e.ResponseCode, &e.ResponseBody, &e.ResponseType, &e.ResponseDelay, &sig, &secret, &e.RetentionDays, &e.CreatedAt, &e.RequestCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(sig), &e.Signature)
	e.Signature.Secret = secret
	e.HasSecret = secret != ""
	return &e, nil
}

func (s *Store) CreateEndpoint(ctx context.Context, name string) (*Endpoint, error) {
	if strings.TrimSpace(name) == "" {
		name = "Untitled endpoint"
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO endpoints (slug, name, response_body, created_at) VALUES (?, ?, 'OK', ?)`,
		NewSlug(), name, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.Endpoint(ctx, id)
}

func (s *Store) Endpoint(ctx context.Context, id int64) (*Endpoint, error) {
	return scanEndpoint(s.db.QueryRowContext(ctx, `SELECT `+endpointCols+` FROM endpoints e WHERE e.id = ?`, id))
}

func (s *Store) EndpointBySlug(ctx context.Context, slug string) (*Endpoint, error) {
	return scanEndpoint(s.db.QueryRowContext(ctx, `SELECT `+endpointCols+` FROM endpoints e WHERE e.slug = ?`, slug))
}

func (s *Store) Endpoints(ctx context.Context) ([]*Endpoint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+endpointCols+` FROM endpoints e ORDER BY e.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Endpoint
	for rows.Next() {
		e, err := scanEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EndpointUpdate holds optional changes; nil fields are left alone.
type EndpointUpdate struct {
	Name          *string           `json:"name"`
	ResponseCode  *int              `json:"responseCode"`
	ResponseBody  *string           `json:"responseBody"`
	ResponseType  *string           `json:"responseType"`
	ResponseDelay *int              `json:"responseDelayMs"`
	RetentionDays *int              `json:"retentionDays"`
	Signature     *signature.Config `json:"signature"`
	Secret        *string           `json:"secret"`
}

func (s *Store) UpdateEndpoint(ctx context.Context, id int64, u EndpointUpdate) (*Endpoint, error) {
	e, err := s.Endpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Name != nil {
		e.Name = *u.Name
	}
	if u.ResponseCode != nil {
		if *u.ResponseCode < 100 || *u.ResponseCode > 599 {
			return nil, fmt.Errorf("response code must be between 100 and 599")
		}
		e.ResponseCode = *u.ResponseCode
	}
	if u.ResponseBody != nil {
		e.ResponseBody = *u.ResponseBody
	}
	if u.ResponseType != nil {
		e.ResponseType = *u.ResponseType
	}
	if u.ResponseDelay != nil {
		e.ResponseDelay = min(max(*u.ResponseDelay, 0), 30000)
	}
	if u.RetentionDays != nil {
		e.RetentionDays = max(*u.RetentionDays, 0)
	}
	secret := e.Signature.Secret
	if u.Signature != nil {
		e.Signature = *u.Signature
	}
	if u.Secret != nil {
		secret = *u.Secret
	}
	sig, _ := json.Marshal(e.Signature)

	_, err = s.db.ExecContext(ctx, `UPDATE endpoints SET name=?, response_code=?, response_body=?, response_type=?, response_delay=?, retention_days=?, signature=?, secret=? WHERE id=?`,
		e.Name, e.ResponseCode, e.ResponseBody, e.ResponseType, e.ResponseDelay, e.RetentionDays, string(sig), secret, id)
	if err != nil {
		return nil, err
	}
	return s.Endpoint(ctx, id)
}

func (s *Store) DeleteEndpoint(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM endpoints WHERE id = ?`, id)
	return err
}

// ---- requests ----

func (s *Store) SaveRequest(ctx context.Context, r *Request) error {
	headers, _ := json.Marshal(r.Headers)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO requests (endpoint_id, method, path, query, headers, body, size, remote_ip, event, signature, received_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		r.EndpointID, r.Method, r.Path, r.Query, string(headers), r.Body, len(r.Body), r.RemoteIP, r.Event, string(r.Signature), r.ReceivedAt.UTC())
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	r.Size = len(r.Body)
	return nil
}

const requestCols = `id, endpoint_id, method, path, query, headers, body, size, remote_ip, event, signature, received_at`

func scanRequest(row interface{ Scan(...any) error }) (*Request, error) {
	var r Request
	var headers, sig string
	err := row.Scan(&r.ID, &r.EndpointID, &r.Method, &r.Path, &r.Query, &headers, &r.Body, &r.Size, &r.RemoteIP, &r.Event, &sig, &r.ReceivedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(headers), &r.Headers)
	r.Signature = signature.Result(sig)
	return &r, nil
}

func (s *Store) Request(ctx context.Context, id int64) (*Request, error) {
	return scanRequest(s.db.QueryRowContext(ctx, `SELECT `+requestCols+` FROM requests WHERE id = ?`, id))
}

// Requests lists the newest requests for an endpoint. q filters on event,
// method, path or body text; before pages backwards by id.
func (s *Store) Requests(ctx context.Context, endpointID int64, q string, before int64, limit int) ([]*Request, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query := `SELECT ` + requestCols + ` FROM requests WHERE endpoint_id = ?`
	args := []any{endpointID}
	if before > 0 {
		query += ` AND id < ?`
		args = append(args, before)
	}
	if q = strings.TrimSpace(q); q != "" {
		like := "%" + q + "%"
		query += ` AND (event LIKE ? OR method LIKE ? OR path LIKE ? OR CAST(body AS TEXT) LIKE ? OR signature = ?)`
		args = append(args, like, like, like, like, q)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Prune deletes requests older than each endpoint's retention. A retention of
// zero keeps requests forever.
func (s *Store) Prune(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
DELETE FROM requests WHERE id IN (
	SELECT r.id FROM requests r JOIN endpoints e ON e.id = r.endpoint_id
	WHERE e.retention_days > 0 AND r.received_at < datetime(?, '-' || e.retention_days || ' days')
)`, now.UTC().Format("2006-01-02 15:04:05"))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) DiskUsage(ctx context.Context, endpointID int64) (int64, error) {
	var n sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT SUM(size + length(headers)) FROM requests WHERE endpoint_id = ?`, endpointID).Scan(&n)
	return n.Int64, err
}

// ---- destinations ----

func (s *Store) AddDestination(ctx context.Context, d *Destination) error {
	if d.MaxAttempts <= 0 {
		d.MaxAttempts = 8
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO destinations (endpoint_id, url, max_attempts, event_filter, enabled) VALUES (?,?,?,?,1)`,
		d.EndpointID, d.URL, d.MaxAttempts, d.EventFilter)
	if err != nil {
		return err
	}
	d.ID, _ = res.LastInsertId()
	d.Enabled = true
	return nil
}

func (s *Store) Destinations(ctx context.Context, endpointID int64) ([]*Destination, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, endpoint_id, url, max_attempts, event_filter, enabled FROM destinations WHERE endpoint_id = ? ORDER BY id`, endpointID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Destination
	for rows.Next() {
		var d Destination
		if err := rows.Scan(&d.ID, &d.EndpointID, &d.URL, &d.MaxAttempts, &d.EventFilter, &d.Enabled); err != nil {
			return nil, err
		}
		out = append(out, &d)
	}
	return out, rows.Err()
}

func (s *Store) DeleteDestination(ctx context.Context, endpointID, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM destinations WHERE id = ? AND endpoint_id = ?`, id, endpointID)
	return err
}

// ---- deliveries (the forwarding queue) ----

func (s *Store) Enqueue(ctx context.Context, requestID int64, destID *int64, url string, maxAttempts int, at time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO deliveries (request_id, destination_id, url, status, max_attempts, next_attempt_at) VALUES (?,?,?,'pending',?,?)`,
		requestID, destID, url, maxAttempts, at.UTC())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Claim leases up to n due deliveries. A leased delivery is invisible to
// other workers until its lease expires, so a crashed worker's jobs are
// picked up again instead of being lost or sent twice concurrently.
func (s *Store) Claim(ctx context.Context, now time.Time, n int, lease time.Duration) ([]*Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `
UPDATE deliveries SET status = 'leased', lease_until = ?
WHERE id IN (
	SELECT id FROM deliveries
	WHERE (status = 'pending' AND next_attempt_at <= ?)
	   OR (status = 'leased' AND lease_until <= ?)
	ORDER BY next_attempt_at LIMIT ?
)
RETURNING id, request_id, destination_id, url, status, attempts, max_attempts, next_attempt_at, last_code, last_error, last_duration`,
		now.Add(lease).UTC(), now.UTC(), now.UTC(), n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Delivery
	for rows.Next() {
		var d Delivery
		var dest sql.NullInt64
		if err := rows.Scan(&d.ID, &d.RequestID, &dest, &d.URL, &d.Status, &d.Attempts, &d.MaxAttempts, &d.NextAttemptAt, &d.LastCode, &d.LastError, &d.LastDuration); err != nil {
			return nil, err
		}
		d.DestinationID = dest.Int64
		out = append(out, &d)
	}
	return out, rows.Err()
}

// Finish records an attempt. next is zero when there is nothing left to try.
func (s *Store) Finish(ctx context.Context, id int64, ok bool, code int, errText string, dur time.Duration, next time.Time) error {
	status := "pending"
	var delivered any
	switch {
	case ok:
		status = "delivered"
		delivered = time.Now().UTC()
	case next.IsZero():
		status = "failed"
	}
	if next.IsZero() {
		next = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE deliveries SET status=?, attempts=attempts+1, last_code=?, last_error=?, last_duration=?, next_attempt_at=?, lease_until=NULL, delivered_at=?
WHERE id=?`, status, code, errText, dur.Milliseconds(), next.UTC(), delivered, id)
	return err
}

func (s *Store) Deliveries(ctx context.Context, requestID int64) ([]*Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, request_id, destination_id, url, status, attempts, max_attempts, next_attempt_at, last_code, last_error, last_duration, delivered_at FROM deliveries WHERE request_id = ? ORDER BY id`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Delivery
	for rows.Next() {
		var d Delivery
		var dest sql.NullInt64
		var delivered sql.NullTime
		if err := rows.Scan(&d.ID, &d.RequestID, &dest, &d.URL, &d.Status, &d.Attempts, &d.MaxAttempts, &d.NextAttemptAt, &d.LastCode, &d.LastError, &d.LastDuration, &delivered); err != nil {
			return nil, err
		}
		d.DestinationID = dest.Int64
		if delivered.Valid {
			d.DeliveredAt = &delivered.Time
		}
		out = append(out, &d)
	}
	return out, rows.Err()
}
