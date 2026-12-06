package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/primodevstudio/hookyard/internal/server"
	"github.com/primodevstudio/hookyard/internal/store"
)

func TestSeedDemo(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "demo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := seedDemo(ctx, st, server.New(st)); err != nil {
		t.Fatal(err)
	}

	eps, _ := st.Endpoints(ctx)
	if len(eps) != 3 {
		t.Fatalf("endpoints = %d, want 3", len(eps))
	}
	valid, invalid := 0, 0
	for _, ep := range eps {
		reqs, _ := st.Requests(ctx, ep.ID, "", 0, 50)
		for _, r := range reqs {
			switch r.Signature {
			case "valid":
				valid++
			case "invalid":
				invalid++
			}
		}
	}
	if valid != 5 || invalid != 1 {
		t.Fatalf("signatures: %d valid, %d invalid; want 5 and 1", valid, invalid)
	}
}

func TestNextReset(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-12-06T04:00:00Z")
	if got := nextReset(now).Format(time.RFC3339); got != "2026-12-07T03:00:00Z" {
		t.Fatalf("nextReset = %s", got)
	}
}
