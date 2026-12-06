<script setup lang="ts">
const { set } = useToken()
const value = ref('')
const error = ref('')

async function submit() {
  error.value = ''
  const res = await fetch('/api/endpoints', { headers: { Authorization: `Bearer ${value.value}` } })
  if (res.status === 401) {
    error.value = 'That token was not accepted.'
    return
  }
  set(value.value)
  await navigateTo('/')
}
</script>

<template>
  <main class="login">
    <form class="card box" @submit.prevent="submit">
      <span class="brand"><img src="/favicon.svg" alt="" width="22" height="22">Hookyard</span>
      <div class="field">
        <label for="token">API token</label>
        <input id="token" v-model="value" class="input mono" type="password" autocomplete="current-password" autofocus>
        <span class="hint">The value of <span class="mono">HOOKYARD_TOKEN</span> on the server.</span>
      </div>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <button class="btn primary" type="submit" :disabled="!value">Continue</button>
    </form>
  </main>
</template>

<style scoped>
.login { min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 20px; }
.box { width: 100%; max-width: 380px; padding: 28px; display: flex; flex-direction: column; gap: 18px; }
.hint { color: var(--muted); font-size: 13px; }
.error { margin: 0; color: var(--bad); }
</style>
