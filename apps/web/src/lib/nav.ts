// The navigation map. One list drives the sidebar, the mobile bar, the router
// and the command palette, so a screen cannot appear in one and be missing in
// another.

import type { MessageKey } from './i18n'

export type NavGroup = 'workspace' | 'manage' | 'personal'

export type NavIconName =
  | 'overview'
  | 'inbox'
  | 'list'
  | 'activity'
  | 'digests'
  | 'traces'
  | 'rules'
  | 'policies'
  | 'channels'
  | 'integrations'
  | 'analytics'
  | 'preferences'
  | 'users'
  | 'settings'
  | 'help'

export interface NavItem {
  id: string
  path: string
  group: NavGroup
  label: MessageKey
  icon: NavIconName
  /** Milestone that delivers the screen. Absent means it is built. */
  plannedIn?: number
  /** Shown in the mobile bottom bar. */
  primary?: boolean
  /** A hosted workspace (open sign-up) can use this screen now. */
  hosted?: boolean
}

export const NAV_GROUPS: { id: NavGroup; label: MessageKey }[] = [
  { id: 'workspace', label: 'nav.group.workspace' },
  { id: 'manage', label: 'nav.group.manage' },
  { id: 'personal', label: 'nav.group.personal' },
]

export const NAV_ITEMS: NavItem[] = [
  { id: 'overview', path: '/overview', group: 'workspace', label: 'nav.overview', icon: 'overview', primary: true },
  { id: 'inbox', path: '/inbox', group: 'workspace', label: 'nav.inbox', icon: 'inbox', primary: true, hosted: true },
  { id: 'all', path: '/all', group: 'workspace', label: 'nav.all', icon: 'list', hosted: true },
  { id: 'activity', path: '/activity', group: 'workspace', label: 'nav.activity', icon: 'activity', primary: true },
  { id: 'digests', path: '/digests', group: 'workspace', label: 'nav.digests', icon: 'digests' },
  { id: 'traces', path: '/traces', group: 'workspace', label: 'nav.traces', icon: 'traces', hosted: true },
  { id: 'rules', path: '/rules', group: 'manage', label: 'nav.rules', icon: 'rules' },
  { id: 'policies', path: '/policies', group: 'manage', label: 'nav.policies', icon: 'policies' },
  { id: 'channels', path: '/channels', group: 'manage', label: 'nav.channels', icon: 'channels' },
  { id: 'integrations', path: '/integrations', group: 'manage', label: 'nav.integrations', icon: 'integrations' },
  { id: 'users', path: '/users', group: 'manage', label: 'nav.users', icon: 'users' },
  { id: 'analytics', path: '/analytics', group: 'manage', label: 'nav.analytics', icon: 'analytics', hosted: true },
  { id: 'preferences', path: '/preferences', group: 'personal', label: 'nav.preferences', icon: 'preferences' },
  { id: 'settings', path: '/settings', group: 'personal', label: 'nav.settings', icon: 'settings', primary: true, hosted: true },
  { id: 'help', path: '/help', group: 'personal', label: 'nav.help', icon: 'help', hosted: true },
]

/** The screen shown at "/". */
export const HOME_PATH = '/inbox'

export function navByPath(path: string): NavItem | undefined {
  return NAV_ITEMS.find((item) => item.path === path)
}

/**
 * The screens to offer. A person of a hosted workspace sees only the screens that a hosted
 * workspace can use now; the service refuses the others.
 */
export function navFor(hosted: boolean): NavItem[] {
  return hosted ? NAV_ITEMS.filter((item) => item.hosted) : NAV_ITEMS
}
