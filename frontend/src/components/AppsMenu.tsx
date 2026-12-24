import { useEffect, useRef, useState } from 'react'
import { MdApps, MdOpenInNew } from 'react-icons/md'
import { SUB_APPS } from '../config/apps'

// Navbar "Apps" dropdown: links out to the sibling applications that share
// this account. Sub-apps live on their own subdomains, so these are plain
// anchors (full navigation), not router links.
export function AppsMenu() {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    function onDown(e: MouseEvent) {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  if (SUB_APPS.length === 0) return null

  return (
    <div className="relative" ref={ref} data-tour="apps-menu">
      <button
        onClick={() => setOpen(o => !o)}
        aria-label="Applications"
        aria-haspopup="menu"
        aria-expanded={open}
        title="Applications"
        className={`flex items-center justify-center w-8 h-8 rounded-full transition-colors cursor-pointer ${
          open ? 'bg-gray-200 text-gray-900' : 'text-gray-500 hover:text-gray-900 hover:bg-gray-100'
        }`}
      >
        <MdApps className="text-xl" />
      </button>
      {open && (
        <div
          role="menu"
          className="absolute right-0 top-full mt-1 w-64 bg-white border border-gray-200 rounded-lg shadow-lg py-1 z-50"
        >
          <div className="px-4 pt-2 pb-1 text-xs font-semibold text-gray-400 uppercase tracking-wider">
            Applications
          </div>
          {SUB_APPS.map(app => (
            <a
              key={app.id}
              role="menuitem"
              href={app.url}
              onClick={() => setOpen(false)}
              className="flex items-center justify-between gap-3 px-4 py-2 hover:bg-gray-50 transition-colors"
            >
              <span className="min-w-0">
                <span className="block text-sm text-gray-900 font-medium truncate">{app.name}</span>
                <span className="block text-xs text-gray-500 truncate">{app.description}</span>
              </span>
              <MdOpenInNew className="text-base text-gray-400 shrink-0" />
            </a>
          ))}
        </div>
      )}
    </div>
  )
}
