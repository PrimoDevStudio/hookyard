<script setup lang="ts">
const route = useRoute()
const api = useApi()
const id = Number(route.params.id)

const endpoint = ref<Endpoint>()
const publicUrl = ref('')
const requests = ref<CapturedRequest[]>([])
const selected = ref<CapturedRequest>()
const deliveries = ref<Delivery[]>([])
const filter = ref('')
const live = ref(false)
const now = ref(Date.now())
const copied = ref('')
const replayUrl = ref('http://localhost:3000/webhooks')
const replayResult = ref('')
const replaying = ref(false)
const showHeaders = ref(true)

const hookUrl = computed(() => endpoint.value ? `${publicUrl.value}/h/${endpoint.value.slug}` : '')

async function loadList() {
  const q = filter.value ? `?q=${encodeURIComponent(filter.value)}` : ''
  requests.value = await api.get<CapturedRequest[]>(`/api/endpoints/${id}/requests${q}`)
  if (!selected.value && requests.value[0]) select(requests.value[0])
}

async function select(r: CapturedRequest) {
  const res = await api.get<{ request: CapturedRequest, deliveries: Delivery[] }>(`/api/requests/${r.id}`)
  selected.value = res.request
  deliveries.value = res.deliveries
  replayResult.value = ''
}

let source: EventSource | undefined
let timer: ReturnType<typeof setInterval> | undefined

onMounted(async () => {
  const [ep, info] = await Promise.all([
    api.get<{ endpoint: Endpoint }>(`/api/endpoints/${id}`),
    api.get<{ publicUrl: string }>('/api/info'),
  ])
  endpoint.value = ep.endpoint
  publicUrl.value = info.publicUrl
  await loadList()

  source = new EventSource(api.streamUrl(id))
  source.onopen = () => { live.value = true }
  source.onerror = () => { live.value = false }
  source.onmessage = (e) => {
    const msg = JSON.parse(e.data)
    if (msg.type !== 'request' || filter.value) return
    const { body, ...summary } = msg.request
    requests.value = [summary, ...requests.value].slice(0, 200)
    if (!selected.value) select(summary)
  }

  timer = setInterval(() => { now.value = Date.now() }, 5000)
})

onBeforeUnmount(() => { source?.close(); clearInterval(timer) })

let filterTimer: ReturnType<typeof setTimeout> | undefined
watch(filter, () => {
  clearTimeout(filterTimer)
  filterTimer = setTimeout(loadList, 250)
})

async function copy(text: string, what: string) {
  await navigator.clipboard.writeText(text)
  copied.value = what
  setTimeout(() => { copied.value = '' }, 1500)
}

async function copyCurl() {
  if (!selected.value) return
  const text = await api.text(`/api/requests/${selected.value.id}/curl?url=${encodeURIComponent(replayUrl.value)}`)
  copy(text, 'curl')
}

async function replay() {
  if (!selected.value) return
  replaying.value = true
  try {
    const res = await api.post<{ status: number, durationMs: number, error: string }>(
      `/api/requests/${selected.value.id}/replay`, { url: replayUrl.value })
    replayResult.value = res.error ? `Failed: ${res.error}` : `Answered ${res.status} in ${res.durationMs} ms`
    await select(selected.value)
  } catch (e: any) {
    replayResult.value = e.message
  } finally {
    replaying.value = false
  }
}

const signatureText: Record<string, string> = {
  valid: 'Signature valid',
  invalid: 'Signature does not match. Check the secret, or the request did not come from the provider.',
  missing: 'No signature header on this request.',
}
</script>

<template>
  <div class="page">
    <header class="topbar">
      <NuxtLink to="/" class="brand"><img src="/favicon.svg" alt="" width="22" height="22">Hookyard</NuxtLink>
      <span class="crumb-sep">/</span>
      <span class="ep-name">{{ endpoint?.name }}</span>
      <span v-if="hookUrl" class="mono hook">{{ hookUrl }}</span>
      <button class="btn" type="button" @click="copy(hookUrl, 'url')">{{ copied === 'url' ? 'Copied' : 'Copy URL' }}</button>
      <NuxtLink :to="`/e/${id}/settings`" class="btn">Settings</NuxtLink>
      <span class="status" :aria-label="live ? 'Listening for requests' : 'Reconnecting'">
        <span class="dot" :class="{ off: !live }" />{{ live ? 'Listening' : 'Reconnecting' }}
      </span>
    </header>

    <div class="body">
      <section class="list">
        <div class="filter">
          <label for="q" class="sr-only">Filter requests</label>
          <input id="q" v-model="filter" class="input" placeholder="Filter: event, path, body, invalid…">
        </div>
        <div class="rows mono">
          <button
            v-for="r in requests" :key="r.id" type="button" class="row"
            :class="{ active: selected?.id === r.id }" @click="select(r)"
          >
            <span class="method">{{ r.method }}</span>
            <span class="event">
              {{ r.event || r.path }}
              <span v-if="r.signature === 'invalid'" class="flag">sig</span>
            </span>
            <span class="when">{{ ago(r.receivedAt, now) }}</span>
          </button>
          <p v-if="!requests.length" class="empty">
            Nothing yet. Send a request to the URL above, or run<br>
            <span class="mono">curl -X POST {{ hookUrl }} -d '{"type":"test"}'</span>
          </p>
        </div>
        <p class="kept">
          Kept for {{ endpoint?.retentionDays ? (endpoint.retentionDays === 1 ? '1 day' : `${endpoint.retentionDays} days`) : 'ever' }}.
          {{ endpoint?.requestCount }} {{ endpoint?.requestCount === 1 ? 'request' : 'requests' }} on this endpoint.
        </p>
      </section>

      <section v-if="selected" class="detail">
        <div class="detail-head">
          <div>
            <h1 class="mono">{{ selected.event || `${selected.method} ${selected.path}` }}</h1>
            <p class="meta">
              Received {{ clock(selected.receivedAt) }} from {{ selected.remoteIp }}, {{ bytes(selected.size) }}
              <template v-if="selected.query">, query <span class="mono">?{{ selected.query }}</span></template>
            </p>
          </div>
          <div class="actions">
            <button class="btn" type="button" @click="copyCurl">{{ copied === 'curl' ? 'Copied' : 'Copy as cURL' }}</button>
          </div>
        </div>

        <div v-if="selected.signature !== 'none'" class="sig card" :class="selected.signature">
          <svg v-if="selected.signature === 'valid'" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" aria-hidden="true"><path d="m5 12 5 5 9-10" /></svg>
          <svg v-else width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" aria-hidden="true"><path d="M12 8v5M12 16.5v.5" /><circle cx="12" cy="12" r="9" /></svg>
          <span>{{ signatureText[selected.signature] }}</span>
        </div>

        <div class="cols">
          <div class="card body-card">
            <div class="card-head">Body</div>
            <pre class="code">{{ prettyBody(selected.body, selected.headers) || '(empty)' }}</pre>
          </div>

          <div class="side">
            <div class="card">
              <div class="card-head">
                Headers
                <button class="link" type="button" @click="showHeaders = !showHeaders">{{ showHeaders ? 'Hide' : 'Show' }}</button>
              </div>
              <div v-if="showHeaders" class="headers mono">
                <div v-for="(vals, k) in selected.headers" :key="k"><span class="hk">{{ k }}:</span> {{ maskHeader(String(k), vals.join(', ')) }}</div>
              </div>
            </div>

            <div class="card">
              <div class="card-head">Replay</div>
              <form class="replay" @submit.prevent="replay">
                <label for="replay-url" class="sr-only">Replay to URL</label>
                <input id="replay-url" v-model="replayUrl" class="input mono" placeholder="http://localhost:3000/webhooks">
                <button class="btn primary" type="submit" :disabled="replaying">{{ replaying ? 'Sending…' : 'Replay' }}</button>
              </form>
              <p v-if="replayResult" class="replay-result">{{ replayResult }}</p>
            </div>

            <div class="card">
              <div class="card-head">Forwarding</div>
              <div class="deliveries mono">
                <p v-if="!deliveries.length" class="none">Not forwarded. Add a destination in settings, or run <span>hookyard listen</span>.</p>
                <div v-for="d in deliveries" :key="d.id" class="delivery">
                  <div class="d-line">
                    <span class="d-url">{{ d.url }}</span>
                    <span :class="d.status === 'delivered' ? 'ok' : d.status === 'failed' ? 'bad' : 'warn'">
                      {{ d.lastCode || d.status }}
                    </span>
                  </div>
                  <div class="d-sub">
                    <span v-if="d.status === 'pending'">retrying {{ new Date(d.nextAttemptAt).toLocaleTimeString() }}, attempt {{ d.attempts + 1 }} of {{ d.maxAttempts }}</span>
                    <span v-else-if="d.status === 'failed'">gave up after {{ d.attempts }} attempts{{ d.lastError ? `: ${d.lastError}` : '' }}</span>
                    <span v-else>attempt {{ d.attempts }} of {{ d.maxAttempts }}</span>
                    <span>{{ d.lastDurationMs }} ms</span>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>
      <section v-else class="detail"><p class="empty">Select a request to see it here.</p></section>
    </div>
  </div>
</template>

<style scoped>
.page { min-height: 100vh; display: flex; flex-direction: column; }
.ep-name { font-weight: 500; }
.hook { font-size: 12px; color: var(--muted); background: #f0f0ec; border-radius: 4px; padding: 3px 8px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 360px; }
.status { margin-left: auto; display: flex; align-items: center; gap: 8px; font-size: 13px; color: var(--muted); }
.dot { width: 8px; height: 8px; border-radius: 4px; background: var(--accent); }
.dot.off { background: #c8c8c2; }

.body { flex: 1; display: flex; flex-wrap: wrap; min-height: 0; }
.list { flex: 1 1 380px; max-width: 460px; background: #fff; border-right: 1px solid var(--line); display: flex; flex-direction: column; }
.filter { padding: 12px 16px; border-bottom: 1px solid #ececE8; }
.rows { flex: 1; overflow: auto; font-size: 12.5px; }
.row { width: 100%; display: grid; grid-template-columns: 52px 1fr 48px; gap: 10px; padding: 11px 16px; border: none; border-bottom: 1px solid var(--line-soft); background: none; text-align: left; cursor: pointer; font-family: var(--mono); }
.row:hover { background: #fafaf8; }
.row.active { background: #fbf3ef; }
.method, .when { color: var(--muted); }
.when { text-align: right; }
.event { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.flag { color: var(--bad); margin-left: 4px; }
.kept { margin: 0; padding: 14px 16px; color: var(--muted); font-size: 13px; border-top: 1px solid var(--line-soft); }

.detail { flex: 999 1 520px; min-width: 0; padding: 24px 28px; display: flex; flex-direction: column; gap: 18px; }
.detail-head { display: flex; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
h1 { margin: 0; font-size: 20px; font-weight: 500; }
.meta { margin: 6px 0 0; color: var(--muted); }
.sig { display: flex; align-items: center; gap: 10px; padding: 12px 14px; }
.sig.valid svg { color: var(--ok); }
.sig.invalid, .sig.missing { color: var(--bad); }

.cols { display: flex; flex-wrap: wrap; gap: 18px; align-items: flex-start; }
.body-card { flex: 1 1 340px; min-width: 0; overflow: hidden; }
.side { flex: 1 1 280px; min-width: 0; display: flex; flex-direction: column; gap: 18px; }
.headers { padding: 12px 14px; font-size: 12px; line-height: 1.9; color: #33332f; word-break: break-all; }
.hk { color: var(--muted); }
.link { border: none; background: none; color: var(--muted); cursor: pointer; font-size: 13px; }
.replay { display: flex; gap: 8px; padding: 12px 14px; }
.replay-result { margin: 0; padding: 0 14px 12px; color: var(--muted); }
.deliveries { padding: 12px 14px; font-size: 12px; line-height: 1.9; display: flex; flex-direction: column; gap: 8px; }
.none { margin: 0; color: var(--muted); font-family: var(--sans); font-size: 13px; line-height: 1.5; }
.none span { font-family: var(--mono); }
.d-line, .d-sub { display: flex; justify-content: space-between; gap: 10px; }
.d-url { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.d-sub { color: var(--muted); }
.ok { color: var(--ok); }
.bad { color: var(--bad); }
.warn { color: var(--warn); }
@media (max-width: 760px) { .list { max-width: none; border-right: none; border-bottom: 1px solid var(--line); max-height: 45vh; } .hook { display: none; } }
</style>
