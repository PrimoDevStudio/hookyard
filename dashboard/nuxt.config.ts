export default defineNuxtConfig({
  compatibilityDate: '2026-01-01',
  ssr: false,
  devtools: { enabled: false },
  css: [
    '@fontsource/instrument-sans/400.css',
    '@fontsource/instrument-sans/500.css',
    '@fontsource/instrument-sans/600.css',
    '@fontsource/jetbrains-mono/400.css',
    '@fontsource/jetbrains-mono/500.css',
    '~/assets/main.css',
  ],
  app: {
    head: {
      title: 'Hookyard',
      link: [
        { rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' },
        { rel: 'apple-touch-icon', href: '/apple-touch-icon.png' },
      ],
      meta: [{ name: 'robots', content: 'noindex' }],
    },
  },
  // During `nuxt dev`, send API calls to a local server.
  nitro: {
    devProxy: { '/api': { target: 'http://localhost:8080/api', changeOrigin: true } },
  },
})
