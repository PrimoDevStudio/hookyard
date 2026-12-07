package server_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/primodevstudio/hookyard/internal/server"
	"github.com/primodevstudio/hookyard/internal/signature"
	"github.com/primodevstudio/hookyard/internal/store"
	"github.com/primodevstudio/hookyard/internal/tunnel"
)

const token = "test-token"

func setup(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(st)
	srv.Token = token
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	return ts, st
}

func api(t *testing.T, ts *httptest.Server, method, path string, body any, out any) int {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rdr)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func TestAPIRequiresToken(t *testing.T) {
	ts, _ := setup(t)
	resp, _ := http.Get(ts.URL + "/api/endpoints")
	if resp.StatusCode != 401 {
		t.Fatalf("got %d", resp.StatusCode)
	}
}

func TestReceiveVerifyAndRespond(t *testing.T) {
	ts, _ := setup(t)

	var ep store.Endpoint
	api(t, ts, "POST", "/api/endpoints", map[string]string{"name": "stripe-staging"}, &ep)
	api(t, ts, "PATCH", fmt.Sprintf("/api/endpoints/%d", ep.ID), map[string]any{
		"signature":    signature.Config{Preset: "stripe"},
		"secret":       "whsec_abc",
		"responseCode": 202,
		"responseBody": `{"received":true}`,
		"responseType": "application/json",
	}, nil)

	body := `{"type":"invoice.paid","data":{"object":{"amount_paid":2900}}}`
	ts0 := fmt.Sprint(time.Now().Unix())
	m := hmac.New(sha256.New, []byte("whsec_abc"))
	m.Write([]byte(ts0 + "." + body))
	sig := "t=" + ts0 + ",v1=" + hex.EncodeToString(m.Sum(nil))

	req, _ := http.NewRequest("POST", ts.URL+"/h/"+ep.Slug+"/billing?source=test", strings.NewReader(body))
	req.Header.Set("Stripe-Signature", sig)
	req.Header.Set("Content-Type", "application/json")
	resp, _ := http.DefaultClient.Do(req)
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 202 || string(got) != `{"received":true}` || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("custom response not used: %d %s", resp.StatusCode, got)
	}

	var list []store.Request
	api(t, ts, "GET", fmt.Sprintf("/api/endpoints/%d/requests", ep.ID), nil, &list)
	if len(list) != 1 {
		t.Fatalf("got %d requests", len(list))
	}
	r := list[0]
	if r.Event != "invoice.paid" || r.Signature != signature.Valid || r.Path != "/billing" || r.Query != "source=test" {
		t.Fatalf("stored request wrong: %+v", r)
	}

	var detail struct {
		Request store.Request `json:"request"`
	}
	api(t, ts, "GET", fmt.Sprintf("/api/requests/%d", r.ID), nil, &detail)
	if detail.Request.BodyText != body {
		t.Fatalf("body not returned: %q", detail.Request.BodyText)
	}

	// Tampered body fails the check but is still captured.
	req, _ = http.NewRequest("POST", ts.URL+"/h/"+ep.Slug, strings.NewReader(`{"type":"invoice.paid","forged":true}`))
	req.Header.Set("Stripe-Signature", sig)
	http.DefaultClient.Do(req)
	api(t, ts, "GET", fmt.Sprintf("/api/endpoints/%d/requests?q=invalid", ep.ID), nil, &list)
	if len(list) != 1 || list[0].Signature != signature.Invalid {
		t.Fatalf("invalid signature not flagged: %+v", list)
	}
}

func TestUnknownEndpoint(t *testing.T) {
	ts, _ := setup(t)
	resp, _ := http.Post(ts.URL+"/h/nope", "text/plain", nil)
	if resp.StatusCode != 404 {
		t.Fatalf("got %d", resp.StatusCode)
	}
}

func TestLiveStream(t *testing.T) {
	ts, _ := setup(t)
	var ep store.Endpoint
	api(t, ts, "POST", "/api/endpoints", nil, &ep)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/api/endpoints/%d/stream?token=%s", ts.URL, ep.ID, token), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	rd.ReadString('\n') // ": connected"

	go http.Post(ts.URL+"/h/"+ep.Slug, "application/json", strings.NewReader(`{"event":"charge.success"}`))

	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatal("stream ended before the event arrived:", err)
		}
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, `"event":"charge.success"`) {
				t.Fatalf("unexpected event: %s", line)
			}
			return
		}
	}
}

func TestReplayAndCurl(t *testing.T) {
	ts, st := setup(t)
	var ep store.Endpoint
	api(t, ts, "POST", "/api/endpoints", nil, &ep)
	http.Post(ts.URL+"/h/"+ep.Slug, "application/json", strings.NewReader(`{"type":"ping"}`))
	reqs, _ := st.Requests(context.Background(), ep.ID, "", 0, 1)

	var got string
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.WriteHeader(204)
	}))
	defer local.Close()

	var out struct{ Status int }
	api(t, ts, "POST", fmt.Sprintf("/api/requests/%d/replay", reqs[0].ID), map[string]string{"url": local.URL}, &out)
	if out.Status != 204 || got != `{"type":"ping"}` {
		t.Fatalf("replay: status %d body %q", out.Status, got)
	}

	ds, _ := st.Deliveries(context.Background(), reqs[0].ID)
	if len(ds) != 1 || ds[0].Status != "delivered" {
		t.Fatalf("replay not recorded: %+v", ds)
	}

	c := server.Curl(reqs[0], "http://localhost:3000/hooks")
	if !strings.Contains(c, "curl -X POST 'http://localhost:3000/hooks'") || !strings.Contains(c, `--data-raw '{"type":"ping"}'`) {
		t.Fatalf("curl output:\n%s", c)
	}
}

func TestTunnelForwardsToLocalAndReportsBack(t *testing.T) {
	ts, st := setup(t)
	var ep store.Endpoint
	api(t, ts, "POST", "/api/endpoints", nil, &ep)

	var mu sync.Mutex
	var gotPath, gotBody string
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotPath, gotBody = r.URL.Path, string(b)
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer local.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	var outMu sync.Mutex
	c := &tunnel.Client{Server: ts.URL, Token: token, Slug: ep.Slug, Forward: local.URL + "/webhooks", Name: "test", Out: lockedWriter{&out, &outMu}}
	go c.Run(ctx)

	// Wait for the tunnel to connect before sending.
	waitFor(t, func() bool { outMu.Lock(); defer outMu.Unlock(); return strings.Contains(out.String(), "Forwarding") })

	http.Post(ts.URL+"/h/"+ep.Slug+"/orders", "application/json", strings.NewReader(`{"type":"order.created"}`))

	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return gotBody != "" })
	if gotPath != "/webhooks/orders" || gotBody != `{"type":"order.created"}` {
		t.Fatalf("tunnel forwarded %q %q", gotPath, gotBody)
	}

	waitFor(t, func() bool {
		reqs, _ := st.Requests(context.Background(), ep.ID, "", 0, 1)
		if len(reqs) == 0 {
			return false
		}
		ds, _ := st.Deliveries(context.Background(), reqs[0].ID)
		return len(ds) == 1 && ds[0].Status == "delivered" && ds[0].URL == "tunnel: test"
	})
}

type lockedWriter struct {
	b  *bytes.Buffer
	mu *sync.Mutex
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

func TestDemoModeRefusesOutboundRequests(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := server.New(st)
	srv.Token = token
	srv.Demo = true
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ep, _ := st.CreateEndpoint(context.Background(), "demo")
	if code := api(t, ts, "POST", fmt.Sprintf("/api/endpoints/%d/destinations", ep.ID), map[string]any{"url": "https://example.com/hook"}, nil); code != http.StatusForbidden {
		t.Fatalf("add destination in demo = %d", code)
	}

	if code := api(t, ts, "PATCH", fmt.Sprintf("/api/endpoints/%d", ep.ID), map[string]any{"responseType": "text/html"}, nil); code != http.StatusForbidden {
		t.Fatalf("html reply in demo = %d", code)
	}
	if code := api(t, ts, "PATCH", fmt.Sprintf("/api/endpoints/%d", ep.ID), map[string]any{"responseType": "application/json; charset=utf-8", "responseBody": `{"ok":true}`}, nil); code != http.StatusOK {
		t.Fatalf("json reply in demo = %d", code)
	}

	resp, err := http.Get(ts.URL + "/api/public/info")
	if err != nil {
		t.Fatal(err)
	}
	var info map[string]any
	json.NewDecoder(resp.Body).Decode(&info)
	resp.Body.Close()
	if info["demo"] != true {
		t.Fatalf("public info = %v", info)
	}
}

func TestRepliesAreSandboxed(t *testing.T) {
	ts, st := setup(t)
	ep, _ := st.CreateEndpoint(context.Background(), "html")
	api(t, ts, "PATCH", fmt.Sprintf("/api/endpoints/%d", ep.ID), map[string]any{"responseType": "text/html", "responseBody": "<script>alert(1)</script>"}, nil)
	resp, err := http.Post(ts.URL+"/h/"+ep.Slug, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.HasPrefix(csp, "sandbox") {
		t.Fatalf("csp = %q", csp)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff")
	}
}
