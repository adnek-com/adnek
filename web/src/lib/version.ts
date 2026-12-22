declare const __APP_VERSION__: string | undefined

/** The build's version (`make build` passes git describe), else "dev". */
export const VERSION = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'dev'
