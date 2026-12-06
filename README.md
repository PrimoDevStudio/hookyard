<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/logo-dark.svg">
    <img src="docs/logo/logo-light.svg" alt="Hookyard" height="48">
  </picture>
</h1>

A self-hosted webhook inbox. Catch webhooks on a stable URL, watch them arrive live, check their signatures, replay them, and forward them to your laptop or another server with retries.

One binary. SQLite storage. Your payloads never leave your server.

![Hookyard dashboard](docs/dashboard.png)

## Why

Hosted inspectors are great for a quick look, but the free tiers keep a few dozen requests, the URLs change, and every payload (often full of customer data) sits on someone else's server. Tunnels like ngrok forward to localhost but are a separate tool with their own account. Hookyard does both, on your own machine:

- **Stable endpoints** that don't change when you restart
- **Live dashboard** showing headers, pretty-printed body and timing
- **Signature checks** for Stripe, Paystack, GitHub, Shopify or any HMAC scheme; failed checks are flagged, never dropped
- **Replay** any request to any URL, or copy it as cURL
- **Forwarding rules** with event filters (`invoice.*`) and exponential backoff, up to an hour between attempts
- **`hookyard listen`** streams requests to your laptop over one websocket, no third-party tunnel
- **Retention you choose**, from a day to forever

## Quick start

```bash
docker run -d --name hookyard -p 8080:8080 -v hookyard:/data \
  -e HOOKYARD_TOKEN=change-me \
  ghcr.io/primodevstudio/hookyard
```

Or download a binary from the releases page and run:

```bash
HOOKYARD_TOKEN=change-me ./hookyard serve
```

Open `http://localhost:8080`, enter the token, create an endpoint and point your provider's webhook settings at the URL it shows. Put it behind HTTPS (Caddy, nginx, Cloudflare) before giving that URL to a provider.

## Forward to your laptop

```bash
hookyard listen t3uc8bk2 \
  --server https://hooks.example.dev \
  --token change-me \
  --forward http://localhost:3000/webhooks
```

```
Forwarding https://hooks.example.dev/h/t3uc8bk2 → http://localhost:3000/webhooks

08:13:58  POST   customer.subscription.created   200    38 ms
08:14:02  POST   invoice.paid                    200    41 ms
08:16:40  POST   invoice.payment_failed          500   112 ms
```

Sub-paths are kept: a webhook sent to `/h/t3uc8bk2/orders` is forwarded to `/webhooks/orders`. Results show up in the dashboard next to server-side forwards. The CLI reconnects on its own if the connection drops.

## Configuration

| Flag | Environment | Default | |
|---|---|---|---|
| `-addr` | `HOOKYARD_ADDR` | `:8080` | Listen address |
| `-db` | `HOOKYARD_DB` | `hookyard.db` | SQLite file |
| `-token` | `HOOKYARD_TOKEN` | none | Token for the dashboard, API and CLI. Set it. |
| `-public-url` | `HOOKYARD_PUBLIC_URL` | from the request | Base URL shown for endpoints |
| `-trust-proxy` | `HOOKYARD_TRUST_PROXY` | `false` | Read client IPs from `X-Forwarded-For` |
| `-demo` | `HOOKYARD_DEMO` | `false` | Public demo mode, see below |
| | `PORT` | | Used when `-addr` and `HOOKYARD_ADDR` are not set, as on Railway |

`hookyard listen` also reads `HOOKYARD_SERVER` (default `http://localhost:8080`) and `HOOKYARD_TOKEN`. Every variable is listed in `.env.example`; with Docker, pass it with `--env-file .env`.

Each endpoint can also set the status, body, content type and delay it answers with, which is handy for testing how a provider handles slow or failing receivers.

## Deploying on Railway

The service builds from the `Dockerfile`; set the health check path to `/healthz`.

1. New service from this repo.
2. Add a volume mounted at `/data`, and set `RAILWAY_RUN_UID=0` (Railway volumes are owned by root and the image runs as an unprivileged user).
3. Set `HOOKYARD_TOKEN` to a long random value and `HOOKYARD_TRUST_PROXY=true`.
4. Generate a domain and set `HOOKYARD_PUBLIC_URL` to it.

For a public demo, set `HOOKYARD_DEMO=true`. The database is wiped and three sample endpoints (Stripe, GitHub, Shopify) are filled with signed deliveries on every start, the token defaults to `demo` and is filled in on the login page, forwarding and replay to other servers are refused, and the process restarts at 03:00 UTC to start fresh.

## How forwarding works

```mermaid
flowchart LR
    P[Provider] -->|POST /h/slug| R[Receiver]
    R --> DB[(SQLite)]
    R --> Q[Delivery queue]
    R --> S[Live stream / CLI tunnel]
    Q -->|lease| W[Worker]
    W -->|2xx| D[Delivered]
    W -->|error| B[Backoff 5s, 10s, 20s … 1h] --> Q
```

Captured requests are stored first and answered straight away; forwarding happens in the background. The worker claims due deliveries with a lease, so a crash in the middle of a send means the job is picked up again once the lease expires, rather than being lost. Original headers and the exact body bytes are forwarded, so the destination can verify the provider's signature itself.

## API

Everything the dashboard does goes through a small JSON API under `/api`, authenticated with `Authorization: Bearer <token>`.

| | |
|---|---|
| `GET /api/endpoints` | List endpoints |
| `POST /api/endpoints` | Create (`{"name": "..."}`) |
| `PATCH /api/endpoints/{id}` | Update response, signature, secret, retention |
| `GET /api/endpoints/{id}/requests?q=&before=&limit=` | Captured requests, newest first |
| `GET /api/endpoints/{id}/stream` | Server-sent events for new requests |
| `GET /api/requests/{id}` | Full request plus delivery attempts |
| `POST /api/requests/{id}/replay` | Replay to `{"url": "..."}` |
| `GET /api/requests/{id}/curl?url=` | The request as a cURL command |
| `GET/POST /api/endpoints/{id}/destinations` | Forwarding rules |

## Development

```bash
make test           # Go tests with the race detector
make web            # build the Nuxt dashboard into web/dist
make run            # build everything and start on :8080 with token "dev"
cd dashboard && npm run dev   # dashboard with hot reload, proxied to :8080
```

## Roadmap

- Postgres storage for larger teams
- Shared endpoints with per-user tokens
- More signature presets (Twilio, Slack, Square)
- Request search across all endpoints
- Schema checks that flag payloads that change shape

## Licence

MIT
