// Package signature verifies webhook signatures for common providers.
package signature

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Result of checking a request.
type Result string

const (
	None    Result = "none"    // endpoint has no check configured
	Valid   Result = "valid"   // signature matched
	Invalid Result = "invalid" // signature present but wrong
	Missing Result = "missing" // check configured, header absent
)

// Config describes how an endpoint checks signatures.
type Config struct {
	Preset string `json:"preset"` // stripe, paystack, github, shopify, custom, or "" for none
	Secret string `json:"-"`

	// Custom preset only.
	Header    string `json:"header,omitempty"`
	Algorithm string `json:"algorithm,omitempty"` // sha1, sha256, sha512
	Encoding  string `json:"encoding,omitempty"`  // hex, base64
	Prefix    string `json:"prefix,omitempty"`    // e.g. "sha256="
}

// Presets lists the presets the dashboard offers, in display order.
var Presets = []string{"stripe", "paystack", "github", "shopify", "custom"}

// StripeTolerance is how old a Stripe timestamp may be before it is rejected.
var StripeTolerance = 5 * time.Minute

// Verify checks body and headers against cfg. now is passed in so tests can
// control Stripe's timestamp window.
func Verify(cfg Config, headers http.Header, body []byte, now time.Time) Result {
	if cfg.Preset == "" {
		return None
	}
	if cfg.Secret == "" {
		return Missing
	}

	switch cfg.Preset {
	case "stripe":
		return verifyStripe(cfg.Secret, headers.Get("Stripe-Signature"), body, now)
	case "paystack":
		return compareHex(headers.Get("X-Paystack-Signature"), sum(sha512.New, cfg.Secret, body))
	case "github":
		h := headers.Get("X-Hub-Signature-256")
		if h == "" {
			return Missing
		}
		return compareHex(strings.TrimPrefix(h, "sha256="), sum(sha256.New, cfg.Secret, body))
	case "shopify":
		return compareBase64(headers.Get("X-Shopify-Hmac-Sha256"), sum(sha256.New, cfg.Secret, body))
	case "custom":
		return verifyCustom(cfg, headers, body)
	}
	return None
}

func verifyStripe(secret, header string, body []byte, now time.Time) Result {
	if header == "" {
		return Missing
	}

	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}

	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return Invalid
	}
	age := now.Sub(time.Unix(unix, 0))
	if age > StripeTolerance || age < -StripeTolerance {
		return Invalid
	}

	signed := append([]byte(ts+"."), body...)
	expected := sum(sha256.New, secret, signed)
	for _, s := range sigs {
		if compareHex(s, expected) == Valid {
			return Valid
		}
	}
	return Invalid
}

func verifyCustom(cfg Config, headers http.Header, body []byte) Result {
	if cfg.Header == "" {
		return None
	}
	got := headers.Get(cfg.Header)
	if got == "" {
		return Missing
	}
	got = strings.TrimPrefix(got, cfg.Prefix)

	var h func() hash.Hash
	switch cfg.Algorithm {
	case "sha1":
		h = sha1.New
	case "sha512":
		h = sha512.New
	default:
		h = sha256.New
	}
	expected := sum(h, cfg.Secret, body)

	if cfg.Encoding == "base64" {
		return compareBase64(got, expected)
	}
	return compareHex(got, expected)
}

func sum(h func() hash.Hash, secret string, body []byte) []byte {
	m := hmac.New(h, []byte(secret))
	m.Write(body)
	return m.Sum(nil)
}

func compareHex(got string, expected []byte) Result {
	if got == "" {
		return Missing
	}
	decoded, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(got)))
	if err != nil || !hmac.Equal(decoded, expected) {
		return Invalid
	}
	return Valid
}

func compareBase64(got string, expected []byte) Result {
	if got == "" {
		return Missing
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(got))
	if err != nil || !hmac.Equal(decoded, expected) {
		return Invalid
	}
	return Valid
}

// EventName pulls a human-readable event name from a request, using the
// conventions of the common providers.
func EventName(headers http.Header, body []byte, parsed map[string]any) string {
	for _, h := range []string{"X-GitHub-Event", "X-Shopify-Topic", "X-Event-Key", "X-Webhook-Event"} {
		if v := headers.Get(h); v != "" {
			return v
		}
	}
	if parsed != nil {
		for _, k := range []string{"type", "event", "event_type", "topic"} {
			if v, ok := parsed[k].(string); ok && v != "" {
				return v
			}
		}
	}
	return ""
}
