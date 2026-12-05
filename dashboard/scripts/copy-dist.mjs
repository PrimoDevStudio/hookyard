import { cpSync, rmSync, mkdirSync, writeFileSync } from 'node:fs'

const target = new URL('../../web/dist/', import.meta.url)
rmSync(target, { recursive: true, force: true })
mkdirSync(target, { recursive: true })
cpSync(new URL('../.output/public/', import.meta.url), target, { recursive: true })
writeFileSync(new URL('.gitkeep', target), '')
console.log('dashboard copied to web/dist')
