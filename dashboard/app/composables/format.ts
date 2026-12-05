export function ago(iso: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000))
  if (s < 5) return 'now'
  if (s < 60) return `${s}s`
  const m = Math.round(s / 60)
  if (m < 60) return `${m}m`
  const h = Math.round(m / 60)
  if (h < 24) return `${h}h`
  return `${Math.round(h / 24)}d`
}

export function bytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

export function clock(iso: string): string {
  return new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

/** Pretty-print JSON bodies; leave everything else as sent. */
export function prettyBody(body: string | undefined, headers: Record<string, string[]>): string {
  if (!body) return ''
  const type = (headers['Content-Type']?.[0] || '').toLowerCase()
  const looksJson = type.includes('json') || /^\s*[[{]/.test(body)
  if (looksJson) {
    try { return JSON.stringify(JSON.parse(body), null, 2) } catch { /* not JSON after all */ }
  }
  if (type.includes('x-www-form-urlencoded')) {
    try {
      return [...new URLSearchParams(body)].map(([k, v]) => `${k} = ${v}`).join('\n')
    } catch { /* fall through */ }
  }
  return body
}

export function maskHeader(name: string, value: string): string {
  const sensitive = /signature|authorization|token|secret|hmac/i.test(name)
  if (!sensitive || value.length < 16) return value
  return `${value.slice(0, 8)}…${value.slice(-4)}`
}

export const presetLabels: Record<string, string> = {
  stripe: 'Stripe',
  paystack: 'Paystack',
  github: 'GitHub',
  shopify: 'Shopify',
  custom: 'Custom HMAC',
  '': 'None',
}

export const presetHeaders: Record<string, string> = {
  stripe: 'Stripe-Signature (HMAC-SHA256)',
  paystack: 'X-Paystack-Signature (HMAC-SHA512)',
  github: 'X-Hub-Signature-256 (HMAC-SHA256)',
  shopify: 'X-Shopify-Hmac-Sha256 (HMAC-SHA256, base64)',
}
