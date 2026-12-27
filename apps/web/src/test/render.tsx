// The one way component tests render: the real providers (language, router, app
// state, toasts) in demo mode, with the network cut off. A test file that uses
// it starts with `// @vitest-environment jsdom`.

import { cleanup, render, type RenderResult } from '@testing-library/react'
import type { ReactElement } from 'react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, vi } from 'vitest'
import { AppProvider } from '../app/AppState'
import { ToastProvider } from '../design/Toast'
import type { Settings } from '../lib/api'
import { resetDemoInbox } from '../lib/demoInbox'
import { I18nProvider } from '../lib/i18n/I18nContext'
import { saveSettings } from '../lib/settings'

export const DEMO_SETTINGS: Settings = { backendUrl: 'http://localhost:8080', apiKey: '', demo: true }

// Vitest runs without globals, so Testing Library cannot register this itself.
afterEach(() => {
  cleanup()
  resetDemoInbox()
  sessionStorage.clear()
  localStorage.clear()
  vi.unstubAllGlobals()
})

interface Options {
  /** The connection the app starts with; demo mode unless a test says otherwise. */
  settings?: Settings
  /** The address the router starts on. */
  route?: string
}

export interface Rendered extends RenderResult {
  /** Stands in for the network and always fails. Demo screens must never call it. */
  network: ReturnType<typeof vi.fn>
}

export function renderWithProviders(ui: ReactElement, { settings = DEMO_SETTINGS, route = '/' }: Options = {}): Rendered {
  const network = vi.fn(() => Promise.reject(new TypeError('component tests have no network')))
  vi.stubGlobal('fetch', network)
  saveSettings(settings)
  const result = render(
    <I18nProvider>
      <AppProvider>
        <ToastProvider>
          <MemoryRouter initialEntries={[route]} future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>{ui}</MemoryRouter>
        </ToastProvider>
      </AppProvider>
    </I18nProvider>,
  )
  return { ...result, network }
}
