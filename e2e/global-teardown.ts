import { writeFileSync } from 'node:fs'
import { compose, external, logs, project } from './lib/stack'

// Saves the server log next to the report (uploaded by CI) and removes the stack with its volumes.
// E2E_KEEP=1 keeps it running for debugging (`docker compose -p <project> down -v` afterwards).
export default async function globalTeardown() {
  if (external) return
  try {
    writeFileSync('test-results/adnek.log', logs())
  } catch {
    // no test-results dir (nothing ran): nothing to keep
  }
  if (process.env.E2E_KEEP === '1') {
    console.log(`[e2e] E2E_KEEP=1: stack ${project()} left running`)
    return
  }
  compose(['down', '-v', '--remove-orphans'])
}
