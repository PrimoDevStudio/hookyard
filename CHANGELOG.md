# Changelog

## 1.0.1 - 2026-12-07

- Endpoint replies are sent with a sandbox Content-Security-Policy and `nosniff`, so a reply written as HTML can't run script against the dashboard's origin
- The public demo only lets endpoints answer with plain text, JSON or XML, up to 2 KB

## 1.0.0 - 2026-12-06

First release.

- Webhook receiver with stable per-endpoint URLs and configurable responses
- Live dashboard (Nuxt, embedded in the binary)
- Signature checks for Stripe, Paystack, GitHub, Shopify and custom HMAC
- Replay and copy-as-cURL
- Forwarding rules with event filters, leases and exponential backoff
- `hookyard listen` tunnel to a local URL
- Per-endpoint retention
- Single binary with the dashboard built in, plus a Docker image
- Railway config and a public demo mode: sample Stripe, GitHub and Shopify endpoints, no forwarding to other servers, nightly reset
