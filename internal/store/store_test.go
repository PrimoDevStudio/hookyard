package store

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneRespectsRetention(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	short, _ := s.CreateEndpoint(ctx, "short")
	forever, _ := s.CreateEndpoint(ctx, "forever")
	zero := 0
	s.UpdateEndpoint(ctx, forever.ID, EndpointUpdate{RetentionDays: &zero})

	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	add := func(ep *Endpoint, age time.Duration) {
		s.SaveRequest(ctx, &Request{EndpointID: ep.ID, Method: "POST", Headers: http.Header{}, ReceivedAt: now.Add(-age)})
	}
	add(short, 8*24*time.Hour)     // older than 7 days: removed
	add(short, 2*24*time.Hour)     // kept
	add(forever, 400*24*time.Hour) // retention 0: kept

	n, err := s.Prune(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned %d, want 1", n)
	}
	left, _ := s.Requests(ctx, short.ID, "", 0, 10)
	kept, _ := s.Requests(ctx, forever.ID, "", 0, 10)
	if len(left) != 1 || len(kept) != 1 {
		t.Fatalf("left %d short, %d forever", len(left), len(kept))
	}
}

func TestUpdateEndpointValidatesAndKeepsSecret(t *testing.T) {
	ctx := context.Background()
	s, _ := Open(filepath.Join(t.TempDir(), "s.db"))
	defer s.Close()
	ep, _ := s.CreateEndpoint(ctx, "")
	if ep.Name != "Untitled endpoint" || len(ep.Slug) != 8 {
		t.Fatalf("defaults: %+v", ep)
	}

	secret := "whsec_1"
	s.UpdateEndpoint(ctx, ep.ID, EndpointUpdate{Secret: &secret})
	name := "renamed"
	updated, _ := s.UpdateEndpoint(ctx, ep.ID, EndpointUpdate{Name: &name})
	if !updated.HasSecret || updated.Signature.Secret != "whsec_1" {
		t.Fatal("secret lost on unrelated update")
	}

	bad := 42
	if _, err := s.UpdateEndpoint(ctx, ep.ID, EndpointUpdate{ResponseCode: &bad}); err == nil {
		t.Fatal("accepted status 42")
	}
}
