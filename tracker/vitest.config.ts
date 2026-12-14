import { defineConfig } from 'vitest/config'

// What scripts/build.mjs defines for the bundles.
export default defineConfig({ define: { __ADNEK_SDK__: JSON.stringify('web/0.0.0-test') } })
