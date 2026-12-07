import fs from 'node:fs'
import path from 'node:path'

const src = path.resolve(import.meta.dirname, '..', 'dist')
const dest = path.resolve(import.meta.dirname, '..', '..', 'server', 'internal', 'webui', 'dist')

fs.rmSync(dest, { recursive: true, force: true })
fs.cpSync(src, dest, { recursive: true })
console.log(`Copied ${src} -> ${dest}`)
