package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"time"

	"github.com/primodevstudio/hookyard/internal/server"
	"github.com/primodevstudio/hookyard/internal/signature"
	"github.com/primodevstudio/hookyard/internal/store"
)

// Secrets used by the demo endpoints. They are shown in the dashboard on
// purpose so visitors can sign their own test requests.
const (
	demoStripeSecret  = "whsec_hookyard_demo"
	demoGitHubSecret  = "hookyard-demo"
	demoShopifySecret = "shpss_hookyard_demo"
)

// wipeDatabase removes the SQLite file and its journal files.
func wipeDatabase(path string) error {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// seedDemo creates a few endpoints and sends them realistic deliveries
// through the normal receiver, so signatures are checked as usual.
func seedDemo(ctx context.Context, st *store.Store, srv *server.Server) error {
	type delivery struct {
		path    string
		body    string
		headers map[string]string
	}

	stripe, err := demoEndpoint(ctx, st, "Stripe (staging)", signature.Config{Preset: "stripe"}, demoStripeSecret)
	if err != nil {
		return err
	}
	github, err := demoEndpoint(ctx, st, "GitHub deploys", signature.Config{Preset: "github"}, demoGitHubSecret)
	if err != nil {
		return err
	}
	shop, err := demoEndpoint(ctx, st, "Shopify orders", signature.Config{Preset: "shopify"}, demoShopifySecret)
	if err != nil {
		return err
	}

	now := time.Now().Unix()
	stripeSig := func(body string) string {
		ts := strconv.FormatInt(now, 10)
		return "t=" + ts + ",v1=" + hexMAC(demoStripeSecret, ts+"."+body)
	}

	paid := `{"id":"evt_1Q8demo","type":"payment_intent.succeeded","data":{"object":{"id":"pi_3Q8demo","amount":4900,"currency":"usd","status":"succeeded"}}}`
	invoice := `{"id":"evt_1Q9demo","type":"invoice.paid","data":{"object":{"id":"in_1Q9demo","amount_paid":1900,"currency":"usd","customer":"cus_Rdemo"}}}`
	failed := `{"id":"evt_1QAdemo","type":"charge.failed","data":{"object":{"id":"ch_3QAdemo","amount":2500,"currency":"usd","failure_code":"card_declined"}}}`
	push := `{"ref":"refs/heads/main","after":"9f2c1e7","repository":{"full_name":"acme/storefront"},"pusher":{"name":"jordan"},"head_commit":{"message":"Fix checkout button on mobile"}}`
	workflow := `{"action":"completed","workflow_run":{"name":"Deploy","conclusion":"success","head_branch":"main","run_number":412},"repository":{"full_name":"acme/storefront"}}`
	order := `{"id":5823190019,"name":"#1042","total_price":"86.00","currency":"USD","line_items":[{"title":"Ceramic pour-over set","quantity":1}],"customer":{"first_name":"Riley","last_name":"Park"}}`

	deliveries := []delivery{
		{"/h/" + github.Slug, push, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=" + hexMAC(demoGitHubSecret, push)}},
		{"/h/" + stripe.Slug, invoice, map[string]string{"Stripe-Signature": stripeSig(invoice)}},
		{"/h/" + shop.Slug, order, map[string]string{"X-Shopify-Topic": "orders/create", "X-Shopify-Hmac-Sha256": b64MAC(demoShopifySecret, order)}},
		{"/h/" + stripe.Slug, failed, map[string]string{"Stripe-Signature": "t=" + strconv.FormatInt(now, 10) + ",v1=" + hexMAC("whsec_old_secret", failed)}},
		{"/h/" + github.Slug, workflow, map[string]string{"X-GitHub-Event": "workflow_run", "X-Hub-Signature-256": "sha256=" + hexMAC(demoGitHubSecret, workflow)}},
		{"/h/" + stripe.Slug, paid, map[string]string{"Stripe-Signature": stripeSig(paid)}},
	}

	h := srv.Handler()
	for _, d := range deliveries {
		req := httptest.NewRequest(http.MethodPost, d.path, bytes.NewBufferString(d.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "hookyard-demo")
		for k, v := range d.headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code >= 500 {
			return fmt.Errorf("seeding %s: HTTP %d", d.path, rec.Code)
		}
	}
	return nil
}

func demoEndpoint(ctx context.Context, st *store.Store, name string, sig signature.Config, secret string) (*store.Endpoint, error) {
	ep, err := st.CreateEndpoint(ctx, name)
	if err != nil {
		return nil, err
	}
	keep := 1
	return st.UpdateEndpoint(ctx, ep.ID, store.EndpointUpdate{Signature: &sig, Secret: &secret, RetentionDays: &keep})
}

func hexMAC(secret, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}

func b64MAC(secret, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// nextReset is the next 03:00 UTC after now.
func nextReset(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, time.UTC)
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}
