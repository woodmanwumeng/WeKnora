// Embedded mode: box-im shows WeKnora's management pages for one space in an
// iframe at /embedded/{tenantId}/{page}. Each iframe works on its own space,
// so the space lives in this browsing context only (memory + window.name) and
// never in the localStorage that every same-origin page shares.

const WINDOW_NAME_PREFIX = 'weknora-embed:'
const ENTRY_PATTERN = /^\/embedded\/(\d{1,19})(?:\/([A-Za-z0-9_\-/]*))?$/

/** Pages an embedded frame may show, relative to /platform/. */
export const EMBEDDED_PAGES = ['knowledge-bases', 'agents', 'toolbox', 'automations', 'settings'] as const

/** Message an embedding page sends to switch the theme without persisting it. */
export const EMBED_THEME_MESSAGE = 'synlink:theme'

let tenantId: string | null = null
let entryPage = 'knowledge-bases'

function stripBase(pathname: string, base: string): string {
  const normalizedBase = base.endsWith('/') ? base.slice(0, -1) : base
  if (normalizedBase && pathname.startsWith(normalizedBase)) {
    return pathname.slice(normalizedBase.length) || '/'
  }
  return pathname
}

function normalizePage(page: string): string {
  const trimmed = page.replace(/^\/+|\/+$/g, '')
  const root = trimmed.split('/')[0]
  return (EMBEDDED_PAGES as readonly string[]).includes(root) ? trimmed : 'knowledge-bases'
}

/** Parses /embedded/{tenantId}/{page}; returns null for any other path. */
export function parseEmbeddedPath(path: string): { tenantId: string; page: string } | null {
  const match = ENTRY_PATTERN.exec(path.length > 1 ? path.replace(/\/+$/, '') : path)
  if (!match) return null
  return { tenantId: match[1], page: normalizePage(match[2] || '') }
}

/**
 * Detects embedded mode once at startup, before any request is sent. The
 * entry URL wins; after in-frame navigation or a frame reload the space is
 * recovered from window.name, which belongs to this frame alone.
 */
export function initEmbedded(
  location: Pick<Location, 'pathname'> = window.location,
  base: string = import.meta.env.BASE_URL || '/',
  win: { name: string } = window,
): string | null {
  const entry = parseEmbeddedPath(stripBase(location.pathname, base))
  if (entry) {
    tenantId = entry.tenantId
    entryPage = entry.page
    win.name = WINDOW_NAME_PREFIX + entry.tenantId
    return tenantId
  }
  if (win.name.startsWith(WINDOW_NAME_PREFIX)) {
    const stored = win.name.slice(WINDOW_NAME_PREFIX.length)
    tenantId = /^\d{1,19}$/.test(stored) ? stored : null
  }
  return tenantId
}

export function embeddedTenantId(): string | null {
  return tenantId
}

export function isEmbedded(): boolean {
  return tenantId !== null
}

/** Where an embedded frame lands after login or on its entry URL. */
export function embeddedLandingPath(): string {
  return `/platform/${entryPage}`
}

/** Whether an embedded frame may navigate to this /platform path. */
export function embeddedAllowedPath(path: string): boolean {
  if (!path.startsWith('/platform/')) return false
  const root = path.slice('/platform/'.length).split('/')[0]
  return (EMBEDDED_PAGES as readonly string[]).includes(root)
}

/**
 * The X-Tenant-ID a request should carry: the frame's space when embedded,
 * otherwise the space the user selected in the standalone UI.
 */
export function selectedTenantHeader(): string | null {
  if (tenantId) return tenantId
  return localStorage.getItem('weknora_selected_tenant_id')
}

const memory = new Map<string, string>()

/**
 * Storage for space-scoped auth state (active space, its knowledge bases,
 * memberships). Embedded frames keep it in memory so two frames on different
 * spaces, and the standalone UI, do not overwrite each other.
 */
export const tenantStorage = {
  getItem(key: string): string | null {
    return tenantId ? (memory.get(key) ?? null) : localStorage.getItem(key)
  },
  setItem(key: string, value: string): void {
    if (tenantId) memory.set(key, value)
    else localStorage.setItem(key, value)
  },
  removeItem(key: string): void {
    if (tenantId) memory.delete(key)
    else localStorage.removeItem(key)
  },
}

/** Test hook: forget the detected embedded state. */
export function resetEmbeddedForTest(): void {
  tenantId = null
  entryPage = 'knowledge-bases'
  memory.clear()
}
