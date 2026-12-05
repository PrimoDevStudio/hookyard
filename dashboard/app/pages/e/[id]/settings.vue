<script setup lang="ts">
const route = useRoute()
const api = useApi()
const id = Number(route.params.id)

const endpoint = ref<Endpoint>()
const diskBytes = ref(0)
const destinations = ref<Destination[]>([])
const presets = ref<string[]>([])
const saved = ref('')
const error = ref('')

const form = reactive({
  name: '',
  preset: '',
  secret: '',
  header: '',
  algorithm: 'sha256',
  encoding: 'hex',
  prefix: '',
  responseCode: 200,
  responseBody: '',
  responseType: 'text/plain',
  responseDelayMs: 0,
  retentionDays: 7,
})

const newDest = reactive({ url: '', maxAttempts: 8, eventFilter: '' })

async function load() {
  const [ep, info, dests] = await Promise.all([
    api.get<{ endpoint: Endpoint, diskBytes: number }>(`/api/endpoints/${id}`),
    api.get<{ presets: string[] }>('/api/info'),
    api.get<Destination[]>(`/api/endpoints/${id}/destinations`),
  ])
  endpoint.value = ep.endpoint
  diskBytes.value = ep.diskBytes
  presets.value = info.presets
  destinations.value = dests
  const e = ep.endpoint
  Object.assign(form, {
    name: e.name,
    preset: e.signature.preset || '',
    secret: '',
    header: e.signature.header || '',
    algorithm: e.signature.algorithm || 'sha256',
    encoding: e.signature.encoding || 'hex',
    prefix: e.signature.prefix || '',
    responseCode: e.responseCode,
    responseBody: e.responseBody,
    responseType: e.responseType,
    responseDelayMs: e.responseDelayMs,
    retentionDays: e.retentionDays,
  })
}

onMounted(load)

async function save() {
  error.value = ''
  try {
    const payload: Record<string, unknown> = {
      name: form.name,
      responseCode: Number(form.responseCode),
      responseBody: form.responseBody,
      responseType: form.responseType,
      responseDelayMs: Number(form.responseDelayMs),
      retentionDays: Number(form.retentionDays),
      signature: form.preset === 'custom'
        ? { preset: 'custom', header: form.header, algorithm: form.algorithm, encoding: form.encoding, prefix: form.prefix }
        : { preset: form.preset },
    }
    if (form.secret) payload.secret = form.secret
    endpoint.value = await api.patch<Endpoint>(`/api/endpoints/${id}`, payload)
    form.secret = ''
    saved.value = 'Saved'
    setTimeout(() => { saved.value = '' }, 1500)
  } catch (e: any) {
    error.value = e.message
  }
}

async function addDestination() {
  error.value = ''
  try {
    const d = await api.post<Destination>(`/api/endpoints/${id}/destinations`, { ...newDest, maxAttempts: Number(newDest.maxAttempts) })
    destinations.value.push(d)
    Object.assign(newDest, { url: '', maxAttempts: 8, eventFilter: '' })
  } catch (e: any) {
    error.value = e.message
  }
}

async function removeDestination(d: Destination) {
  await api.del(`/api/endpoints/${id}/destinations/${d.id}`)
  destinations.value = destinations.value.filter(x => x.id !== d.id)
}

async function removeEndpoint() {
  if (!confirm(`Delete ${endpoint.value?.name} and every request captured on it?`)) return
  await api.del(`/api/endpoints/${id}`)
  await navigateTo('/')
}

const retry = (n: number) => n <= 1 ? 'None' : `${n}, backoff to ${n >= 11 ? '1 h' : `${Math.round(5 * 2 ** (n - 2) / 60) || '<1'} min`}`
</script>

<template>
  <div>
    <header class="topbar">
      <NuxtLink to="/" class="brand">hookyard</NuxtLink>
      <span class="crumb-sep">/</span>
      <NuxtLink :to="`/e/${id}`">{{ endpoint?.name }}</NuxtLink>
      <span class="crumb-sep">/</span>
      <span>Settings</span>
    </header>

    <main v-if="endpoint" class="wrap">
      <form class="card section" @submit.prevent="save">
        <h2>Endpoint</h2>
        <div class="field">
          <label for="name">Name</label>
          <input id="name" v-model="form.name" class="input">
        </div>

        <h2>Signature check</h2>
        <div class="presets" role="radiogroup" aria-label="Signature preset">
          <button
            v-for="p in [...presets, '']" :key="p" type="button" role="radio" :aria-checked="form.preset === p"
            class="preset" :class="{ on: form.preset === p }" @click="form.preset = p"
          >
            {{ presetLabels[p] ?? p }}
          </button>
        </div>
        <template v-if="form.preset">
          <p v-if="presetHeaders[form.preset]" class="hint">Checks <span class="mono">{{ presetHeaders[form.preset] }}</span>.</p>
          <div v-if="form.preset === 'custom'" class="grid4">
            <div class="field"><label for="h">Header</label><input id="h" v-model="form.header" class="input mono" placeholder="X-Signature"></div>
            <div class="field"><label for="alg">Algorithm</label><select id="alg" v-model="form.algorithm" class="select"><option>sha256</option><option>sha512</option><option>sha1</option></select></div>
            <div class="field"><label for="enc">Encoding</label><select id="enc" v-model="form.encoding" class="select"><option>hex</option><option>base64</option></select></div>
            <div class="field"><label for="pre">Prefix</label><input id="pre" v-model="form.prefix" class="input mono" placeholder="sha256="></div>
          </div>
          <div class="field">
            <label for="secret">Signing secret</label>
            <input id="secret" v-model="form.secret" class="input mono" type="password" autocomplete="off" :placeholder="endpoint.hasSecret ? 'Saved. Type to replace it.' : 'Paste the secret from the provider'">
            <span class="hint">Stored on this server only. Requests that fail the check are kept and flagged, never dropped.</span>
          </div>
        </template>

        <h2>Response to the sender</h2>
        <div class="grid3">
          <div class="field"><label for="code">Status</label><input id="code" v-model="form.responseCode" class="input mono" type="number" min="100" max="599"></div>
          <div class="field"><label for="type">Content type</label><input id="type" v-model="form.responseType" class="input mono"></div>
          <div class="field"><label for="delay">Delay (ms)</label><input id="delay" v-model="form.responseDelayMs" class="input mono" type="number" min="0" max="30000"></div>
        </div>
        <div class="field"><label for="rb">Body</label><textarea id="rb" v-model="form.responseBody" class="textarea mono" rows="3" /></div>

        <h2>Retention</h2>
        <div class="grid3">
          <div class="field">
            <label for="ret">Keep requests for</label>
            <select id="ret" v-model.number="form.retentionDays" class="select">
              <option :value="1">1 day</option><option :value="7">7 days</option><option :value="30">30 days</option><option :value="90">90 days</option><option :value="0">Forever</option>
            </select>
          </div>
        </div>
        <p class="hint">Disk use for this endpoint: {{ bytes(diskBytes) }}. Payloads never leave this server.</p>

        <div class="save">
          <p v-if="error" class="error" role="alert">{{ error }}</p>
          <span class="saved">{{ saved }}</span>
          <button class="btn primary" type="submit">Save changes</button>
        </div>
      </form>

      <section class="card section">
        <h2>Forwarding</h2>
        <p class="hint">Every captured request that matches is sent on, with its original headers and body. Failed deliveries retry with exponential backoff.</p>
        <div class="dest head mono"><span>Destination</span><span>Retries</span><span>Only events</span><span /></div>
        <div v-for="d in destinations" :key="d.id" class="dest">
          <span class="mono url">{{ d.url }}</span>
          <span>{{ retry(d.maxAttempts) }}</span>
          <span class="mono">{{ d.eventFilter || 'All' }}</span>
          <button class="btn" type="button" :aria-label="`Remove ${d.url}`" @click="removeDestination(d)">Remove</button>
        </div>
        <p v-if="!destinations.length" class="hint">No destinations. To forward to your laptop instead, run <span class="mono">hookyard listen {{ endpoint.slug }} --forward http://localhost:3000/webhooks</span>.</p>
        <form class="dest add" @submit.prevent="addDestination">
          <input v-model="newDest.url" class="input mono" placeholder="https://staging.example.com/hooks" aria-label="Destination URL">
          <input v-model="newDest.maxAttempts" class="input mono" type="number" min="1" max="20" aria-label="Maximum attempts">
          <input v-model="newDest.eventFilter" class="input mono" placeholder="invoice.*, charge.*" aria-label="Only these events">
          <button class="btn" type="submit" :disabled="!newDest.url">Add</button>
        </form>
      </section>

      <section class="card section danger-zone">
        <h2>Delete endpoint</h2>
        <p class="hint">Removes the URL and every request captured on it.</p>
        <div><button class="btn danger" type="button" @click="removeEndpoint">Delete endpoint</button></div>
      </section>
    </main>
  </div>
</template>

<style scoped>
.wrap { max-width: 880px; margin: 0 auto; padding: 32px 24px 56px; display: flex; flex-direction: column; gap: 20px; }
.section { padding: 22px; display: flex; flex-direction: column; gap: 14px; }
h2 { margin: 6px 0 0; font-size: 16px; font-weight: 600; }
h2:first-child { margin-top: 0; }
.hint { margin: 0; color: var(--muted); font-size: 13px; line-height: 1.5; }
.presets { display: flex; flex-wrap: wrap; gap: 8px; }
.preset { height: 38px; padding: 0 14px; border-radius: 8px; border: 1px solid #dcdcd6; background: #fff; cursor: pointer; }
.preset.on { border: 1.5px solid var(--ink); background: var(--ink); color: #fff; font-weight: 500; }
.grid3 { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; }
.grid4 { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; }
.save { display: flex; justify-content: flex-end; align-items: center; gap: 12px; }
.saved { color: var(--ok); }
.error { margin: 0 auto 0 0; color: var(--bad); }
.dest { display: grid; grid-template-columns: minmax(0, 2fr) minmax(0, 1fr) minmax(0, 1fr) 90px; gap: 10px; align-items: center; }
.dest.head { font-size: 12.5px; color: var(--muted); }
.url { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 13px; }
@media (max-width: 680px) { .grid3, .grid4, .dest { grid-template-columns: 1fr; } }
</style>
