import { lazy, Suspense } from 'react'
import { HashRouter, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { AppProvider, useApp } from './app/AppState'
import { AuthGate } from './app/AuthGate'
import { Shell } from './app/Shell'
import { SettingsDialog } from './components/SettingsDialog'
import { Welcome } from './components/Welcome'
import { ToastProvider } from './design/Toast'
import { HOME_PATH, NAV_ITEMS } from './lib/nav'
import { authClientFor } from './lib/auth'
import { connectSettings } from './lib/settings'

const ResetPasswordPage = lazy(() => import('./pages/ResetPasswordPage'))
const VerifyEmailPage = lazy(() => import('./pages/VerifyEmailPage'))
const InboxPage = lazy(() => import('./pages/InboxPage'))
const OverviewPage = lazy(() => import('./pages/OverviewPage'))
const ActivityPage = lazy(() => import('./pages/ActivityPage'))
const AnalyticsPage = lazy(() => import('./pages/AnalyticsPage'))
const RulesPage = lazy(() => import('./pages/RulesPage'))
const PoliciesPage = lazy(() => import('./pages/PoliciesPage'))
const ChannelsPage = lazy(() => import('./pages/ChannelsPage'))
const IntegrationsPage = lazy(() => import('./pages/IntegrationsPage'))
const PreferencesPage = lazy(() => import('./pages/PreferencesPage'))
const HelpPage = lazy(() => import('./pages/HelpPage'))
const UsersPage = lazy(() => import('./pages/UsersPage'))
const DigestsPage = lazy(() => import('./pages/DigestsPage'))
const TracesPage = lazy(() => import('./pages/TracesPage'))
const AllPage = lazy(() => import('./pages/AllPage'))
const SettingsPage = lazy(() => import('./pages/SettingsPage'))
const PlannedPage = lazy(() => import('./pages/PlannedPage'))

/** Screens that exist today. Everything else in the navigation resolves to a plain "not built yet" page. */
const BUILT: Record<string, React.ReactElement> = {
  inbox: <InboxPage />,
  overview: <OverviewPage />,
  all: <AllPage />,
  help: <HelpPage />,
  users: <UsersPage />,
  digests: <DigestsPage />,
  traces: <TracesPage />,
  preferences: <PreferencesPage />,
  channels: <ChannelsPage />,
  integrations: <IntegrationsPage />,
  rules: <RulesPage />,
  policies: <PoliciesPage />,
  activity: <ActivityPage />,
  analytics: <AnalyticsPage />,
  settings: <SettingsPage />,
}

/** The screens that the links in account emails open. No sign-in is necessary. */
const LINK_PAGES = { '/reset-password': ResetPasswordPage, '/verify-email': VerifyEmailPage }

function Screens() {
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const { welcome, tryDemo, settingsOpen, closeSettings, saveConnection, settings } = useApp()

  const dialog = <SettingsDialog open={settingsOpen} settings={settings} onClose={closeSettings} onSave={saveConnection} />

  const LinkPage = LINK_PAGES[pathname as keyof typeof LINK_PAGES]
  if (LinkPage) {
    const done = () => {
      // After a first visit from an email link, show the sign-in screen, not the welcome screen.
      if (welcome) saveConnection(connectSettings(settings))
      navigate('/', { replace: true })
    }
    return (
      <Suspense fallback={null}>
        <LinkPage client={authClientFor(settings)} onDone={done} />
      </Suspense>
    )
  }

  if (welcome) {
    return (
      <>
        <Welcome onTryDemo={tryDemo} onConnect={() => saveConnection(connectSettings(settings))} />
        {dialog}
      </>
    )
  }

  return (
    <>
      <AuthGate>
        <Routes>
          <Route element={<Shell />}>
            <Route index element={<Navigate to={HOME_PATH} replace />} />
            {NAV_ITEMS.map((item) => (
              <Route key={item.id} path={item.path} element={BUILT[item.id] ?? <PlannedPage item={item} />} />
            ))}
            <Route path="*" element={<Navigate to={HOME_PATH} replace />} />
          </Route>
        </Routes>
      </AuthGate>
      {dialog}
    </>
  )
}

/**
 * Hash routing keeps deep links working on GitHub Pages and behind any static
 * host, where the server cannot rewrite unknown paths to index.html.
 */
export default function App() {
  return (
    <AppProvider>
      <ToastProvider>
        <HashRouter>
          <Screens />
        </HashRouter>
      </ToastProvider>
    </AppProvider>
  )
}
