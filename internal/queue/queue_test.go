package queue

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/primodevstudio/hookyard/internal/store"
)

func setup(t *testing.T) (*store.Store, *store.Endpoint) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e, err := s.CreateEndpoint(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	return s, e
}

func capture(t *testing.T, s *store.Store, e *store.Endpoint, event string) *store.Request {
	t.Helper()
	r := &store.Request{
		EndpointID: e.ID, Method: "POST", Path: "/", Headers: http.Header{"Content-Type": {"application/json"}, "Stripe-Signature": {"t=1,v1=abc"}},
		Body: []byte(`{"type":"` + event + `"}`), RemoteIP: "203.0.113.9", Event: event, Signature: "valid", ReceivedAt: time.Now(),
	}
	if err := s.SaveRequest(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}
	for i, w := range want {
		if got := Backoff(i + 1); got != w {
			t.Fatalf("attempt %d: got %s want %s", i+1, got, w)
		}
	}
	if got := Backoff(30); got != time.Hour {
		t.Fatalf("cap: got %s", got)
	}
}

func TestMatchEvent(t *testing.T) {
	cases := map[string]bool{"": true, "invoice.*": true, "charge.*, invoice.paid": true, "customer.*": false}
	for f, want := range cases {
		if got := MatchEvent(f, "invoice.paid"); got != want {
			t.Fatalf("%q: got %v", f, got)
		}
	}
}

func TestDeliversWithHeadersAndRetriesOnFailure(t *testing.T) {
	ctx := context.Background()
	s, e := setup(t)

	var calls atomic.Int32
	var gotSig, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		gotSig = r.Header.Get("Stripe-Signature")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if n == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()

	s.AddDestination(ctx, &store.Destination{EndpointID: e.ID, URL: srv.URL, MaxAttempts: 3, EventFilter: "invoice.*"})
	s.AddDestination(ctx, &store.Destination{EndpointID: e.ID, URL: srv.URL + "/never", EventFilter: "customer.*"})

	req := capture(t, s, e, "invoice.paid")
	if err := Dispatch(ctx, s, req); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	w := NewWorker(s)
	w.Now = func() time.Time { return now }

	if n, _ := w.Tick(ctx); n != 1 {
		t.Fatalf("first tick attempted %d, want 1 (filter should skip the customer.* destination)", n)
	}
	ds, _ := s.Deliveries(ctx, req.ID)
	if ds[0].Status != "pending" || ds[0].LastCode != 503 || ds[0].Attempts != 1 {
		t.Fatalf("after failure: %+v", ds[0])
	}

	// Not due yet.
	if n, _ := w.Tick(ctx); n != 0 {
		t.Fatalf("retried before backoff elapsed")
	}

	now = now.Add(6 * time.Second)
	w.Tick(ctx)
	ds, _ = s.Deliveries(ctx, req.ID)
	if ds[0].Status != "delivered" || ds[0].Attempts != 2 {
		t.Fatalf("after retry: %+v", ds[0])
	}
	if gotSig != "t=1,v1=abc" || gotBody != `{"type":"invoice.paid"}` {
		t.Fatalf("forwarded request lost data: sig=%q body=%q", gotSig, gotBody)
	}
}

func TestGivesUpAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	s, e := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()

	req := capture(t, s, e, "invoice.paid")
	s.Enqueue(ctx, req.ID, nil, srv.URL, 2, time.Now())

	now := time.Now()
	w := NewWorker(s)
	w.Now = func() time.Time { return now }
	w.Tick(ctx)
	now = now.Add(time.Minute)
	w.Tick(ctx)
	now = now.Add(time.Hour)
	if n, _ := w.Tick(ctx); n != 0 {
		t.Fatal("kept retrying after max attempts")
	}
	ds, _ := s.Deliveries(ctx, req.ID)
	if ds[0].Status != "failed" || ds[0].Attempts != 2 {
		t.Fatalf("got %+v", ds[0])
	}
}

func TestLeasePreventsDoubleClaimAndRecoversAfterCrash(t *testing.T) {
	ctx := context.Background()
	s, e := setup(t)
	req := capture(t, s, e, "x")
	s.Enqueue(ctx, req.ID, nil, "http://127.0.0.1:1", 3, time.Now())

	now := time.Now()
	first, _ := s.Claim(ctx, now, 10, time.Minute)
	second, _ := s.Claim(ctx, now, 10, time.Minute)
	if len(first) != 1 || len(second) != 0 {
		t.Fatalf("claimed %d then %d", len(first), len(second))
	}

	// The first worker died without finishing; after the lease the job is
	// available again.
	again, _ := s.Claim(ctx, now.Add(2*time.Minute), 10, time.Minute)
	if len(again) != 1 {
		t.Fatalf("expired lease not reclaimed")
	}
}
