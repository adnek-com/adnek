// React and Next.js: an error boundary that reports what it catches as an unhandled exception.
import { Component, type ReactNode } from 'react'
import { type Capture, captureException } from './index.js'

export { type Capture, type CaptureOptions, captureException } from './index.js'

export interface AdnekErrorBoundaryProps {
  children?: ReactNode
  /** Shown instead of the children after an error; a function gets the error and reset() to render them again. */
  fallback?: ReactNode | ((p: { error: unknown; reset: () => void }) => ReactNode)
  /** Where errors go; default captureException (window.adnek). */
  capture?: Capture
}

interface State {
  failed: boolean
  error?: unknown
}

export class AdnekErrorBoundary extends Component<AdnekErrorBoundaryProps, State> {
  state: State = { failed: false }

  static getDerivedStateFromError(error: unknown): State {
    return { failed: true, error }
  }

  componentDidCatch(error: unknown): void {
    ;(this.props.capture ?? captureException)(error, { handled: false })
  }

  reset = (): void => this.setState({ failed: false, error: undefined })

  render(): ReactNode {
    if (!this.state.failed) return this.props.children
    const { fallback } = this.props
    return typeof fallback === 'function'
      ? fallback({ error: this.state.error, reset: this.reset })
      : (fallback ?? null)
  }
}
