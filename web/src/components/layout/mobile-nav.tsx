/*
 * The menus on a phone. Below md the icon rail and the product menu are
 * hidden, so a button in the header opens them in a sheet from the left.
 * The rail and the product menu render their own links into it (portals into
 * two slots), so each page still has one list of links; the button shows
 * only when a page has one of them.
 */
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'

import { MenuIcon } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetHeader, SheetTitle, SheetTrigger } from '@/components/ui/sheet'
import { t } from '@/lib/i18n'

type Slot = 'rail' | 'menu'

interface MobileNavState {
  open: boolean
  setOpen: (open: boolean) => void
  /** How many menus the page has; the button hides at 0. */
  menus: number
  register: () => () => void
  slots: Record<Slot, HTMLElement | null>
  /** Attach a slot's element (its ref); state setters, so they stay the same between renders. */
  attach: Record<Slot, (el: HTMLElement | null) => void>
}

const MobileNavContext = createContext<MobileNavState | null>(null)

export function MobileNavProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const [menus, setMenus] = useState(0)
  const [rail, setRail] = useState<HTMLElement | null>(null)
  const [menu, setMenu] = useState<HTMLElement | null>(null)
  const register = useCallback(() => {
    setMenus((n) => n + 1)
    return () => setMenus((n) => n - 1)
  }, [])
  const value = useMemo(
    () => ({
      open,
      setOpen,
      menus,
      register,
      slots: { rail, menu },
      attach: { rail: setRail, menu: setMenu },
    }),
    [open, menus, register, rail, menu]
  )
  return <MobileNavContext.Provider value={value}>{children}</MobileNavContext.Provider>
}

/** The header's menu button and its sheet, on phones only. */
export function MobileNavButton() {
  const nav = useContext(MobileNavContext)
  if (!nav || nav.menus === 0) return null
  return (
    <Sheet open={nav.open} onOpenChange={nav.setOpen}>
      <SheetTrigger asChild>
        <Button
          variant="text"
          className="mr-2 -ml-1 px-1.5 md:hidden [&_svg]:!h-5 [&_svg]:!w-5"
          icon={<MenuIcon />}
          aria-label={t('common:mobileNav.openMenu')}
        />
      </SheetTrigger>
      <SheetContent side="left" className="w-72 max-w-[85vw] gap-0 bg-dash-sidebar p-0">
        <SheetHeader className="border-b px-6 py-3">
          <SheetTitle className="text-sm font-normal">{t('common:mobileNav.menu')}</SheetTitle>
        </SheetHeader>
        <div className="grow overflow-y-auto">
          <SlotTarget slot="rail" />
          {/* A line between the two, when the page has both. */}
          <SlotTarget slot="menu" className="border-t empty:border-t-0 [div:empty+&]:border-t-0" />
        </div>
      </SheetContent>
    </Sheet>
  )
}

/** Where a menu's links go in the sheet. */
function SlotTarget({ slot, className }: { slot: Slot; className?: string }) {
  const attach = useContext(MobileNavContext)?.attach[slot]
  return <div ref={attach} className={className} />
}

/**
 * Renders a menu's links into the sheet's slot while the sheet is open, and
 * tells the header the page has a menu. Following a link closes the sheet.
 */
export function MobileNavPortal({ slot, children }: { slot: Slot; children: ReactNode }) {
  const nav = useContext(MobileNavContext)
  const register = nav?.register
  useEffect(() => register?.(), [register])
  const target = nav?.open ? nav.slots[slot] : null
  if (!nav || !target) return null
  return createPortal(
    <div
      onClick={(e) => {
        if ((e.target as HTMLElement).closest('a')) nav.setOpen(false)
      }}
    >
      {children}
    </div>,
    target
  )
}
