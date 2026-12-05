package signature

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"testing"
	"time"
)

var body = []byte(`{"type":"invoice.paid","id":"evt_1"}`)

func TestStripe(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ts := fmt.Sprint(now.Unix())
	m := hmac.New(sha256.New, []byte("whsec_test"))
	m.Write([]byte(ts + "."))
	m.Write(body)
	good := hex.EncodeToString(m.Sum(nil))

	cases := []struct {
		name   string
		header string
		now    time.Time
		want   Result
	}{
		{"valid", "t=" + ts + ",v1=" + good, now, Valid},
		{"second signature valid", "t=" + ts + ",v1=deadbeef,v1=" + good, now, Valid},
		{"wrong secret", "t=" + ts + ",v1=" + hex.EncodeToString(make([]byte, 32)), now, Invalid},
		{"too old", "t=" + ts + ",v1=" + good, now.Add(10 * time.Minute), Invalid},
		{"missing", "", now, Missing},
		{"garbage", "nonsense", now, Invalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := http.Header{}
			if c.header != "" {
				h.Set("Stripe-Signature", c.header)
			}
			got := Verify(Config{Preset: "stripe", Secret: "whsec_test"}, h, body, c.now)
			if got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestPaystack(t *testing.T) {
	h := http.Header{}
	m := hmac.New(sha512.New, []byte("sk_test"))
	m.Write(body)
	h.Set("X-Paystack-Signature", hex.EncodeToString(m.Sum(nil)))

	if got := Verify(Config{Preset: "paystack", Secret: "sk_test"}, h, body, time.Now()); got != Valid {
		t.Fatalf("got %s", got)
	}
	if got := Verify(Config{Preset: "paystack", Secret: "other"}, h, body, time.Now()); got != Invalid {
		t.Fatalf("got %s", got)
	}
}

func TestGitHubAndShopify(t *testing.T) {
	m := hmac.New(sha256.New, []byte("s3cret"))
	m.Write(body)
	raw := m.Sum(nil)

	gh := http.Header{}
	gh.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(raw))
	if got := Verify(Config{Preset: "github", Secret: "s3cret"}, gh, body, time.Now()); got != Valid {
		t.Fatalf("github: %s", got)
	}

	sh := http.Header{}
	sh.Set("X-Shopify-Hmac-Sha256", base64.StdEncoding.EncodeToString(raw))
	if got := Verify(Config{Preset: "shopify", Secret: "s3cret"}, sh, body, time.Now()); got != Valid {
		t.Fatalf("shopify: %s", got)
	}
	if got := Verify(Config{Preset: "shopify", Secret: "s3cret"}, sh, []byte("tampered"), time.Now()); got != Invalid {
		t.Fatalf("shopify tampered: %s", got)
	}
}

func TestCustomAndNone(t *testing.T) {
	m := hmac.New(sha256.New, []byte("k"))
	m.Write(body)
	h := http.Header{}
	h.Set("X-Sig", "v1:"+hex.EncodeToString(m.Sum(nil)))

	cfg := Config{Preset: "custom", Secret: "k", Header: "X-Sig", Algorithm: "sha256", Encoding: "hex", Prefix: "v1:"}
	if got := Verify(cfg, h, body, time.Now()); got != Valid {
		t.Fatalf("custom: %s", got)
	}
	if got := Verify(Config{}, h, body, time.Now()); got != None {
		t.Fatalf("none: %s", got)
	}
	if got := Verify(Config{Preset: "github"}, h, body, time.Now()); got != Missing {
		t.Fatalf("no secret: %s", got)
	}
}

func TestEventName(t *testing.T) {
	h := http.Header{}
	if got := EventName(h, body, map[string]any{"type": "invoice.paid"}); got != "invoice.paid" {
		t.Fatalf("got %q", got)
	}
	h.Set("X-GitHub-Event", "push")
	if got := EventName(h, body, nil); got != "push" {
		t.Fatalf("got %q", got)
	}
}
