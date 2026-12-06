<script setup lang="ts">
const api = useApi()
const endpoints = ref<Endpoint[]>([])
const publicUrl = ref('')
const name = ref('')
const loading = ref(true)

onMounted(async () => {
  const [eps, info] = await Promise.all([
    api.get<Endpoint[]>('/api/endpoints'),
    api.get<{ publicUrl: string }>('/api/info'),
  ])
  endpoints.value = eps
  publicUrl.value = info.publicUrl
  loading.value = false
})

async function create() {
  const ep = await api.post<Endpoint>('/api/endpoints', { name: name.value })
  await navigateTo(`/e/${ep.id}`)
}
</script>

<template>
  <div>
    <header class="topbar">
      <span class="brand"><img src="/favicon.svg" alt="" width="22" height="22">Hookyard</span>
    </header>

    <main class="wrap">
      <div class="head">
        <h1>Endpoints</h1>
        <form class="new" @submit.prevent="create">
          <label for="name" class="sr-only">New endpoint name</label>
          <input id="name" v-model="name" class="input" placeholder="Name, e.g. stripe-staging">
          <button class="btn primary" type="submit">New endpoint</button>
        </form>
      </div>

      <div class="card">
        <p v-if="loading" class="empty">Loading…</p>
        <p v-else-if="!endpoints.length" class="empty">
          No endpoints yet. Create one, then point a provider's webhook settings at its URL.
        </p>
        <NuxtLink v-for="ep in endpoints" :key="ep.id" :to="`/e/${ep.id}`" class="row">
          <div class="name">{{ ep.name }}</div>
          <div class="mono url">{{ publicUrl }}/h/{{ ep.slug }}</div>
          <div class="count">{{ ep.requestCount }} {{ ep.requestCount === 1 ? 'request' : 'requests' }}</div>
        </NuxtLink>
      </div>
    </main>
  </div>
</template>

<style scoped>
.wrap { max-width: 980px; margin: 0 auto; padding: 32px 24px; display: flex; flex-direction: column; gap: 20px; }
.head { display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; }
h1 { margin: 0; font-size: 22px; font-weight: 600; }
.new { display: flex; gap: 8px; flex: 0 1 420px; }
.row { display: grid; grid-template-columns: 200px minmax(0, 1fr) 110px; gap: 16px; padding: 14px 16px; border-top: 1px solid var(--line-soft); align-items: center; }
.row:first-of-type { border-top: none; }
.row:hover { background: #fafaf8; }
.name { font-weight: 500; }
.url { font-size: 12.5px; color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.count { color: var(--muted); text-align: right; }
@media (max-width: 640px) { .row { grid-template-columns: 1fr; gap: 4px; } .count { text-align: left; } }
</style>
