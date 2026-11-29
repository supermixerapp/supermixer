import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'

import { WarningIcon } from '@/components/icons'
import { useProfile } from '@/lib/api/hooks'

import { GlobalNotice } from './global-notice'
import { LayoutHeader } from './layout-header'
import { MobileNavProvider } from './mobile-nav'
import { Trans } from '@/lib/i18n'

/** Header across the top; optional icon rail and content below (Studio's layout). */
export function AppShell({ sidebar, title, children }: { sidebar?: ReactNode; title?: string; children: ReactNode }) {
  return (
    <MobileNavProvider>
      <div className="flex h-full flex-col">
        <GlobalNotice />
        <DefaultPasswordBanner />
        <LayoutHeader title={title} />
        <div className="flex min-h-0 flex-1">
          {sidebar}
          <main className="flex min-w-0 flex-1 flex-col overflow-hidden">{children}</main>
        </div>
      </div>
    </MobileNavProvider>
  )
}

/** Shown on every page while the signed-in account uses the bootstrap password. */
function DefaultPasswordBanner() {
  const { data: me } = useProfile()
  if (!me?.default_password) return null
  return (
    <div
      role="alert"
      className="flex shrink-0 items-center justify-center gap-2 border-b border-warning-500 bg-warning-200 px-4 py-1.5 text-xs text-foreground"
    >
      <Trans i18nKey="common:appShell.youAreSignedInWithThe" components={{ warningicon: <WarningIcon size={14} className="text-warning-600" />, a: <Link to="/account/me" hash="password" className="text-link" /> }} />
    </div>
  )
}
