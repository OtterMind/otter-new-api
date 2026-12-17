const header = document.querySelector('.site-header')
const headerMenus = [...header.querySelectorAll('details')]
const systemTheme = matchMedia('(prefers-color-scheme: dark)')
const themeButtons = [...document.querySelectorAll('[data-theme-choice]')]
const themeStorageKey = 'newapi:theme:v1:mode'

let theme = 'system'
try {
  const savedTheme = localStorage.getItem(themeStorageKey)
  if (['light', 'dark', 'system'].includes(savedTheme)) theme = savedTheme
} catch {
  // Theme switching remains available when storage is disabled.
}

function applyTheme() {
  const systemMode = systemTheme.matches ? 'dark' : 'light'
  const resolvedTheme = theme === 'system' ? systemMode : theme
  document.documentElement.dataset.theme = resolvedTheme
  document
    .querySelector('.theme-icon use')
    .setAttribute('href', resolvedTheme === 'dark' ? '#i-moon' : '#i-sun')
  themeButtons.forEach((button) => {
    button.setAttribute('aria-pressed', button.dataset.themeChoice === theme)
  })
}

themeButtons.forEach((button) => {
  button.addEventListener('click', () => {
    theme = button.dataset.themeChoice
    try {
      localStorage.setItem(themeStorageKey, theme)
    } catch {
      // The current page still reflects the chosen theme.
    }
    applyTheme()
    const menu = button.closest('details')
    menu.open = false
    menu.querySelector('summary').focus()
  })
})
systemTheme.addEventListener('change', applyTheme)
applyTheme()

headerMenus.forEach((menu) => {
  menu.addEventListener('toggle', () => {
    if (menu.open) {
      headerMenus
        .filter((other) => other !== menu)
        .forEach((other) => {
          other.open = false
        })
    }
  })
})
document.addEventListener('click', (event) => {
  headerMenus
    .filter((menu) => menu.open && !menu.contains(event.target))
    .forEach((menu) => {
      menu.open = false
    })
})
header.addEventListener('keydown', (event) => {
  if (event.key !== 'Escape') return
  const active = headerMenus.find((menu) => menu.open)
  if (active) {
    active.open = false
    active.querySelector('summary').focus()
  }
})
function updateHeader() {
  header.classList.toggle('is-scrolled', scrollY > 20)
}
addEventListener('scroll', updateHeader, { passive: true })
updateHeader()

const accountLink = header.querySelector('.header-login')
const consoleLink = header.querySelector('.desktop-nav a[href$="/dashboard"]')
if (accountLink && consoleLink) {
  const signInHref = accountLink.getAttribute('href')
  const signInLabel = accountLink.textContent
  const mobileSignIn = [...header.querySelectorAll('.mobile-menu a')].find(
    (link) => link.getAttribute('href') === signInHref
  )
  let lastConfirmed = 0
  let refreshing = false
  let recheck = false

  function hasSessionHint() {
    return document.cookie
      .split(';')
      .some((cookie) => cookie.trim() === 'new_api_has_session=1')
  }

  function renderAccount(user) {
    const username = user?.username?.trim()
    accountLink.classList.toggle('is-session-avatar', Boolean(username))
    if (mobileSignIn) mobileSignIn.hidden = Boolean(username)
    if (!username) {
      accountLink.href = signInHref
      accountLink.textContent = signInLabel
      accountLink.removeAttribute('aria-label')
      accountLink.removeAttribute('title')
      accountLink.style.removeProperty('--avatar-color')
      return
    }

    const displayName = user.display_name?.trim() || username
    const label = `${displayName} · ${consoleLink.textContent.trim()}`
    let hash = 0
    for (let i = 0; i < username.length; i++) {
      hash = (hash * 31 + username.charCodeAt(i)) >>> 0
    }
    const hue = hash % 360
    accountLink.style.setProperty('--avatar-color', `hsl(${hue} 62% 42%)`)
    accountLink.textContent = [...username][0].toUpperCase()
    accountLink.href = consoleLink.href
    accountLink.setAttribute('aria-label', label)
    accountLink.title = label
  }

  async function refreshAccount() {
    for (const delay of [0, 80, 200, 500]) {
      if (delay) await new Promise((resolve) => setTimeout(resolve, delay))
      if (!hasSessionHint()) return null
      const response = await fetch('/api/user/auth/refresh', {
        method: 'POST',
        credentials: 'same-origin',
        cache: 'no-store',
        redirect: 'error',
      })
      if (response.status === 401) return null
      if (!response.ok && response.status !== 409) return undefined
      const result = await response.json()
      const user = result.data?.user
      if (
        response.ok &&
        result.success === true &&
        typeof user?.username === 'string'
      ) {
        return { username: user.username, display_name: user.display_name }
      }
      if (response.status !== 409 || result.code !== 'AUTH_REFRESH_RACE') {
        return undefined
      }
    }
  }

  async function syncAccount(force = false) {
    if (!hasSessionHint()) {
      lastConfirmed = 0
      renderAccount(null)
      return
    }
    if (refreshing) {
      recheck ||= force
      return
    }
    if (!force && Date.now() - lastConfirmed < 60000) return
    refreshing = true
    try {
      // Share the console's browser lock because a refresh rotates the session cookie.
      const user = navigator.locks
        ? await navigator.locks.request('new-api:auth-refresh', refreshAccount)
        : await refreshAccount()
      if (!hasSessionHint()) {
        lastConfirmed = 0
        renderAccount(null)
      } else if (!recheck && user !== undefined) {
        // Only a confirmed live session may suppress another check on return.
        lastConfirmed = user ? Date.now() : 0
        renderAccount(user)
      }
    } catch {
      // Keep the current navigation usable during a connection failure.
    } finally {
      refreshing = false
      if (recheck) {
        recheck = false
        syncAccount(true)
      }
    }
  }

  function handleAccountEvent(event) {
    if (event?.kind === 'signed_out' || event?.kind === 'authenticated') {
      syncAccount(true)
    }
  }

  if (typeof BroadcastChannel === 'function') {
    const channel = new BroadcastChannel('new-api:auth-session')
    channel.addEventListener('message', (event) =>
      handleAccountEvent(event.data)
    )
  } else {
    addEventListener('storage', (event) => {
      if (event.key !== 'new-api:auth-session:event' || !event.newValue) return
      try {
        handleAccountEvent(JSON.parse(event.newValue))
      } catch {
        // Ignore malformed events.
      }
    })
  }
  addEventListener('pageshow', (event) => {
    if (event.persisted) syncAccount(true)
  })
  addEventListener('focus', () => syncAccount())
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) syncAccount()
  })
  syncAccount()
}

// Show the console notice as plain text, including on the static docs pages.
const notice = header.querySelector('[data-notice]')
notice?.closest('details').addEventListener('toggle', async (event) => {
  if (!event.target.open) return
  try {
    const response = await fetch('/api/notice')
    const result = await response.json()
    if (!response.ok || !result.success) throw new Error('Notice unavailable')
    notice.textContent = result.data || '暂无公告'
  } catch {
    notice.textContent = '公告加载失败，请稍后重试。'
  }
})
