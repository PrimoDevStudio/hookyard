const TOKEN_KEY = 'hookyard.token'

export function useToken() {
  const token = useState<string>('token', () => {
    try { return localStorage.getItem(TOKEN_KEY) || '' } catch { return '' }
  })
  function set(value: string) {
    token.value = value
    try { localStorage.setItem(TOKEN_KEY, value) } catch { /* private mode */ }
  }
  return { token, set }
}

export class ApiError extends Error {
  constructor(public status: number, message: string) { super(message) }
}

export function useApi() {
  const { token } = useToken()

  async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const res = await fetch(path, {
      method,
      headers: {
        'Content-Type': 'application/json',
        ...(token.value ? { Authorization: `Bearer ${token.value}` } : {}),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    if (res.status === 401) {
      await navigateTo('/login')
      throw new ApiError(401, 'Token required')
    }
    if (res.status === 204) return undefined as T
    const text = await res.text()
    const data = text ? JSON.parse(text) : undefined
    if (!res.ok) throw new ApiError(res.status, data?.error || res.statusText)
    return data as T
  }

  return {
    get: <T>(p: string) => request<T>('GET', p),
    post: <T>(p: string, b?: unknown) => request<T>('POST', p, b ?? {}),
    patch: <T>(p: string, b: unknown) => request<T>('PATCH', p, b),
    del: (p: string) => request<void>('DELETE', p),
    text: async (p: string) => {
      const res = await fetch(p, { headers: token.value ? { Authorization: `Bearer ${token.value}` } : {} })
      return res.text()
    },
    streamUrl: (endpointId: number) =>
      `/api/endpoints/${endpointId}/stream${token.value ? `?token=${encodeURIComponent(token.value)}` : ''}`,
  }
}

export interface SignatureConfig {
  preset: string
  header?: string
  algorithm?: string
  encoding?: string
  prefix?: string
}

export interface Endpoint {
  id: number
  slug: string
  name: string
  responseCode: number
  responseBody: string
  responseType: string
  responseDelayMs: number
  signature: SignatureConfig
  hasSecret: boolean
  retentionDays: number
  createdAt: string
  requestCount: number
}

export interface CapturedRequest {
  id: number
  endpointId: number
  method: string
  path: string
  query: string
  headers: Record<string, string[]>
  body?: string
  size: number
  remoteIp: string
  event: string
  signature: 'none' | 'valid' | 'invalid' | 'missing'
  receivedAt: string
}

export interface Delivery {
  id: number
  url: string
  status: 'pending' | 'leased' | 'delivered' | 'failed'
  attempts: number
  maxAttempts: number
  nextAttemptAt: string
  lastCode: number
  lastError: string
  lastDurationMs: number
}

export interface Destination {
  id: number
  url: string
  maxAttempts: number
  eventFilter: string
  enabled: boolean
}
