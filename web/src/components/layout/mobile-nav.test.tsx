import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'

import { MobileNavButton, MobileNavPortal, MobileNavProvider } from './mobile-nav'

/** A header with the button, and a page with a rail and/or a product menu. */
function Page({ rail = true, menu = true }: { rail?: boolean; menu?: boolean }) {
  return (
    <MobileNavProvider>
      <header>
        <MobileNavButton />
      </header>
      {rail && (
        <MobileNavPortal slot="rail">
          <a href="#database">Database</a>
        </MobileNavPortal>
      )}
      {menu && (
        <MobileNavPortal slot="menu">
          <a href="#tables">Tables</a>
        </MobileNavPortal>
      )}
    </MobileNavProvider>
  )
}

describe('mobile menu', () => {
  it('has no button on a page without menus', () => {
    render(<Page rail={false} menu={false} />)
    expect(screen.queryByRole('button', { name: 'Open menu' })).toBeNull()
  })

  it('is for phones only, and shows nothing until opened', () => {
    render(<Page />)
    expect(screen.getByRole('button', { name: 'Open menu' }).className).toContain('md:hidden')
    expect(screen.queryByRole('link', { name: 'Tables' })).toBeNull()
  })

  it('opens with the rail first, then the section menu, and closes on a link', async () => {
    const user = userEvent.setup()
    render(<Page />)
    await user.click(screen.getByRole('button', { name: 'Open menu' }))

    const dialog = await screen.findByRole('dialog', { name: 'Menu' })
    const links = [...dialog.querySelectorAll('a')].map((a) => a.textContent)
    expect(links).toEqual(['Database', 'Tables'])

    await user.click(screen.getByRole('link', { name: 'Tables' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('shows just the section menu where there is no rail (Account, Instance)', async () => {
    const user = userEvent.setup()
    render(<Page rail={false} />)
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    const dialog = await screen.findByRole('dialog')
    expect([...dialog.querySelectorAll('a')].map((a) => a.textContent)).toEqual(['Tables'])
  })

  it('drops the button when the page loses its menus', async () => {
    const user = userEvent.setup()
    function Toggle() {
      const [menu, setMenu] = useState(true)
      return (
        <>
          <button onClick={() => setMenu(false)}>Leave</button>
          <Page rail={false} menu={menu} />
        </>
      )
    }
    render(<Toggle />)
    expect(screen.getByRole('button', { name: 'Open menu' })).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Leave' }))
    expect(screen.queryByRole('button', { name: 'Open menu' })).toBeNull()
  })
})
