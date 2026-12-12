// Static server for the demo site (no dependencies). Fills the snippet placeholders from the environment
// and serves app/index.html for every /app/* route (history routing).
//   ADNEK_URL=https://analytics.example.com ADNEK_SITE=1 node serve.mjs   -> http://localhost:4321
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { extname, join, normalize } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('.', import.meta.url))
const port = Number(process.env.PORT || 4321)
const adnekURL = (process.env.ADNEK_URL || 'http://localhost:8080').replace(/\/$/, '')
const site = process.env.ADNEK_SITE || '1'
const types = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.css': 'text/css', '.pdf': 'application/pdf' }

createServer(async (req, res) => {
  let path = decodeURIComponent(new URL(req.url, 'http://x').pathname)
  if (path.endsWith('/')) path += 'index.html'
  if (path.startsWith('/app/') && !extname(path)) path = '/app/index.html'
  const file = normalize(join(root, path))
  if (!file.startsWith(root) || file.includes(`${join(root, 'e2e')}`)) return res.writeHead(404).end()
  try {
    let body = await readFile(file)
    const type = types[extname(file)] || 'application/octet-stream'
    if (type.startsWith('text/html')) {
      body = body.toString().replaceAll('{{ADNEK_URL}}', adnekURL).replaceAll('{{ADNEK_SITE}}', site)
    }
    res.writeHead(200, { 'Content-Type': type, 'Cache-Control': 'no-store' }).end(body)
  } catch {
    res.writeHead(404).end('not found')
  }
}).listen(port, () => console.log(`demo site on http://localhost:${port} -> adnek ${adnekURL}, site ${site}`))
