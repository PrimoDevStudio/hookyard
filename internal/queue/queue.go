// Package queue forwards captured requests to destinations with retries.
package queue

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/primodevstudio/hookyard/internal/store"
)

// Hop-by-hop and transport headers that must not be copied when forwarding.
var skipHeaders = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Transfer-Encoding": true,
	"Upgrade": true, "Te": true, "Trailer": true, "Host": true, "Content-Length": true,
	"Accept-Encoding": true, "X-Forwarded-For": true, "X-Forwarded-Proto": true, "X-Forwarded-Host": true,
}

type Worker struct {
	Store    *store.Store
	Client   *http.Client
	Interval time.Duration
	Batch    int
	Lease    time.Duration
	Now      func() time.Time
	Log      *slog.Logger
}

func NewWorker(s *store.Store) *Worker {
	return &Worker{
		Store:    s,
		Client:   &http.Client{Timeout: 15 * time.Second},
		Interval: time.Second,
		Batch:    10,
		Lease:    time.Minute,
		Now:      time.Now,
		Log:      slog.Default(),
	}
}

// Backoff returns the wait before attempt n+1: 5s, 10s, 20s ... capped at 1h.
func Backoff(attempt int) time.Duration {
	d := time.Duration(5*math.Pow(2, float64(attempt-1))) * time.Second
	return min(d, time.Hour)
}

// MatchEvent reports whether event matches a comma-separated list of globs
// such as "invoice.*, charge.succeeded". An empty filter matches everything.
func MatchEvent(filter, event string) bool {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return true
	}
	for _, f := range strings.Split(filter, ",") {
		if ok, _ := path.Match(strings.TrimSpace(f), event); ok {
			return true
		}
	}
	return false
}

// Dispatch queues a request for every enabled destination of its endpoint
// whose filter matches.
func Dispatch(ctx context.Context, s *store.Store, r *store.Request) error {
	dests, err := s.Destinations(ctx, r.EndpointID)
	if err != nil {
		return err
	}
	for _, d := range dests {
		if !d.Enabled || !MatchEvent(d.EventFilter, r.Event) {
			continue
		}
		id := d.ID
		if _, err := s.Enqueue(ctx, r.ID, &id, d.URL, d.MaxAttempts, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(w.Interval)
	defer t.Stop()
	for {
		if _, err := w.Tick(ctx); err != nil && ctx.Err() == nil {
			w.Log.Error("forwarding", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick claims and attempts one batch. It returns how many were attempted.
func (w *Worker) Tick(ctx context.Context) (int, error) {
	jobs, err := w.Store.Claim(ctx, w.Now(), w.Batch, w.Lease)
	if err != nil {
		return 0, err
	}
	for _, d := range jobs {
		w.attempt(ctx, d)
	}
	return len(jobs), nil
}

func (w *Worker) attempt(ctx context.Context, d *store.Delivery) {
	req, err := w.Store.Request(ctx, d.RequestID)
	if err != nil {
		w.Store.Finish(ctx, d.ID, false, 0, "request no longer stored", 0, time.Time{})
		return
	}

	start := time.Now()
	code, sendErr := Send(ctx, w.Client, d.URL, req)
	dur := time.Since(start)

	ok := sendErr == nil && code >= 200 && code < 300
	errText := ""
	if sendErr != nil {
		errText = sendErr.Error()
	} else if !ok {
		errText = fmt.Sprintf("destination answered %d", code)
	}

	var next time.Time
	if !ok && d.Attempts+1 < d.MaxAttempts {
		next = w.Now().Add(Backoff(d.Attempts + 1))
	}
	if err := w.Store.Finish(ctx, d.ID, ok, code, errText, dur, next); err != nil {
		w.Log.Error("recording delivery", "id", d.ID, "err", err)
	}
}

// Send replays a stored request to url with its original method, headers and
// body, and returns the response status.
func Send(ctx context.Context, c *http.Client, url string, r *store.Request) (int, error) {
	target := url
	if r.Query != "" {
		sep := "?"
		if strings.Contains(url, "?") {
			sep = "&"
		}
		target += sep + r.Query
	}
	out, err := http.NewRequestWithContext(ctx, r.Method, target, bytes.NewReader(r.Body))
	if err != nil {
		return 0, err
	}
	for k, vs := range r.Headers {
		if skipHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vs {
			out.Header.Add(k, v)
		}
	}
	out.Header.Set("X-Hookyard-Request", fmt.Sprint(r.ID))

	resp, err := c.Do(out)
	if err != nil {
		return 0, err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	return resp.StatusCode, nil
}
