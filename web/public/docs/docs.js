const menu = document.querySelector('[data-menu]')
const search = document.querySelector('[data-search-dialog]')
const query = document.querySelector('#search-query')
const results = document.querySelector('.search-results')
const searchHint = document.querySelector('.search-hint')
const searchEmpty = document.querySelector('.search-empty')
const status = document.querySelector('[data-status]')
let sidebar
let pendingNavigation
let searchOrigin
let searchIndex
let stopParticles

function bindLayout() {
  sidebar = document.querySelector('.sidebar')
  stopParticles?.()
  const canvas = document.querySelector('.docs-particles')
  stopParticles =
    canvas && typeof startParticles === 'function'
      ? startParticles(canvas)
      : undefined
}

function setMenu(isOpen) {
  sidebar.classList.toggle('is-open', isOpen)
  menu.setAttribute('aria-expanded', String(isOpen))
  menu.setAttribute('aria-label', isOpen ? '关闭文档导航' : '打开文档导航')
  if (isOpen) {
    ;(
      sidebar.querySelector('[aria-current="page"]') ??
      sidebar.querySelector('a')
    )?.focus()
  }
}

menu.addEventListener('click', () =>
  setMenu(menu.getAttribute('aria-expanded') === 'false')
)
const mobileLayout = matchMedia('(max-width: 760px)')
mobileLayout.addEventListener('change', () => setMenu(false))

bindLayout()

function goToSection(hash) {
  const target =
    hash &&
    document.querySelector(`#${CSS.escape(decodeURIComponent(hash.slice(1)))}`)
  if (target) target.scrollIntoView({ behavior: 'instant' })
  else scrollTo({ top: 0, behavior: 'instant' })
}

function prepareSidebar(previous, next) {
  const oldNav = previous.querySelector('nav')
  const nextNav = next.querySelector('nav')
  if (oldNav.dataset.category !== nextNav.dataset.category) return 0
  const oldFolders = [...oldNav.querySelectorAll('details')]
  nextNav.querySelectorAll('details').forEach((folder, i) => {
    if (oldFolders[i]?.open) folder.open = true
  })
  return oldNav.querySelector('.sidebar-group').scrollTop
}

async function navigate(url, addHistory) {
  pendingNavigation?.abort()
  const route = document.documentElement.dataset.docRoute
  if (url.pathname === route) {
    if (addHistory && url.href !== location.href) {
      history.pushState(null, '', url)
    }
    goToSection(url.hash)
    return
  }

  const request = new AbortController()
  pendingNavigation = request
  const layout = document.querySelector('.docs-layout')
  layout.setAttribute('aria-busy', 'true')
  try {
    const response = await fetch(url.pathname + url.search, {
      signal: request.signal,
    })
    if (!response.ok) throw new Error('Documentation page unavailable')
    const next = new DOMParser().parseFromString(
      await response.text(),
      'text/html'
    )
    const nextLayout = next.querySelector('.docs-layout')
    if (next.documentElement.dataset.docRoute !== url.pathname || !nextLayout) {
      throw new Error('Invalid documentation page')
    }
    if (request.signal.aborted) return
    const sidebarScroll = prepareSidebar(
      sidebar,
      nextLayout.querySelector('.sidebar')
    )
    if (addHistory) history.pushState(null, '', url)
    document.documentElement.dataset.docRoute = url.pathname
    document.title = next.title
    document.querySelector('meta[name="description"]').content =
      next.querySelector('meta[name="description"]').content
    layout.replaceWith(nextLayout)
    bindLayout()
    const chapters = sidebar.querySelector('.sidebar-group')
    chapters.scrollTop = sidebarScroll
    const activeLink = sidebar.querySelector('[aria-current="page"]')
    if (activeLink && !sidebarScroll) {
      const position =
        activeLink.getBoundingClientRect().bottom -
        chapters.getBoundingClientRect().top
      if (position > chapters.clientHeight) {
        chapters.scrollTop = position - chapters.clientHeight / 2
      }
    }
    goToSection(url.hash)
    document.querySelector('main').focus({ preventScroll: true })
  } catch (error) {
    if (error.name !== 'AbortError') location.assign(url)
  } finally {
    if (pendingNavigation === request) pendingNavigation = null
    layout.removeAttribute('aria-busy')
  }
}

addEventListener('popstate', () => navigate(new URL(location.href), false))
document.addEventListener('click', (event) => {
  if (!menu.contains(event.target) && !sidebar.contains(event.target)) {
    setMenu(false)
  }
  const trigger = event.target.closest('[data-search]')
  if (trigger) openSearch(trigger)
  const anchor = event.target.closest('a[href]')
  if (
    !anchor ||
    event.defaultPrevented ||
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey ||
    anchor.target ||
    anchor.hasAttribute('download')
  ) {
    return
  }
  const url = new URL(anchor.href)
  const isDoc =
    url.origin === location.origin &&
    url.pathname.startsWith('/docs/') &&
    url.pathname.endsWith('/')
  if (!isDoc) return
  if (url.pathname === location.pathname && url.hash && !search.open) return
  event.preventDefault()
  setMenu(false)
  if (search.open) search.close()
  navigate(url, true)
})

function addSearchEntries(data) {
  return data.flatMap(([title, description, href, sections]) => [
    { title, description, href, group: '' },
    ...sections.map(([fragment, label]) => ({
      title: label,
      description: '',
      href: `${href}#${encodeURIComponent(fragment)}`,
      group: title,
    })),
  ])
}

function renderResults() {
  const text = query.value.trim().toLowerCase()
  const terms = text.split(/\s+/)
  const matches =
    text && searchIndex
      ? searchIndex
          .filter(({ title, description, group }) => {
            const haystack = `${title} ${description} ${group}`.toLowerCase()
            return terms.every((term) => haystack.includes(term))
          })
          .sort((a, b) => score(b) - score(a))
          .slice(0, 10)
      : []

  function score({ title, group }) {
    const lowercase = title.toLowerCase()
    let titleScore = 0
    if (lowercase === text) titleScore = 9
    else if (lowercase.startsWith(text)) titleScore = 6
    else if (lowercase.includes(text)) titleScore = 3
    return titleScore + (group ? 0 : 1)
  }

  const links = matches.map(({ title, href, group }) => {
    const anchor = document.createElement('a')
    anchor.href = href
    anchor.textContent = title
    if (group) {
      const label = document.createElement('small')
      label.textContent = group
      anchor.append(label)
    }
    return anchor
  })
  searchHint.hidden = Boolean(text && searchIndex)
  searchEmpty.hidden = !text || !searchIndex || matches.length > 0
  results.replaceChildren(...links)
}

function openSearch(trigger) {
  if (search.open) return
  setMenu(false)
  searchOrigin = trigger
  query.value = ''
  renderResults()
  search.showModal()
  if (searchIndex) return
  searchHint.textContent = '正在加载文档索引…'
  fetch('/docs/zh-CN/search-index.json')
    .then((response) => {
      if (!response.ok) throw new Error('Search index unavailable')
      return response.json()
    })
    .then((data) => {
      searchIndex = addSearchEntries(data)
      searchHint.textContent = '搜索页面及标题。'
      renderResults()
    })
    .catch(() => {
      searchHint.textContent = '搜索暂时不可用。'
    })
}

search
  .querySelector('[data-close-search]')
  .addEventListener('click', () => search.close())
search.addEventListener('close', () => {
  if (!document.querySelector('main').matches(':focus')) searchOrigin?.focus()
})
search.addEventListener('click', (event) => {
  if (event.target === search) {
    const bounds = search.getBoundingClientRect()
    if (
      event.clientX < bounds.left ||
      event.clientX > bounds.right ||
      event.clientY < bounds.top ||
      event.clientY > bounds.bottom
    ) {
      search.close()
    }
  }
})
query.addEventListener('input', renderResults)
search.addEventListener('keydown', (event) => {
  const links = [...results.querySelectorAll('a')]
  if (!links.length) return
  const current = links.indexOf(document.activeElement)
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    links[(current + 1) % links.length].focus()
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault()
    ;(links[current - 1] ?? query).focus()
  }
  if (event.key === 'Enter' && document.activeElement === query) {
    event.preventDefault()
    links[0].click()
  }
})
document.addEventListener('keydown', (event) => {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
    event.preventDefault()
    openSearch(
      document.querySelector(
        mobileLayout.matches ? '.docs-mobile-search' : '.docs-search'
      )
    )
  }
  if (event.key === 'Escape' && search.open) {
    event.preventDefault()
    search.close()
    return
  }
  if (event.key === 'Escape' && sidebar.classList.contains('is-open')) {
    setMenu(false)
    menu.focus()
  }
})

document.addEventListener('click', async (event) => {
  const button = event.target.closest('button')
  if (!button) return
  if (button.matches('.code-copy')) {
    const code = button.closest('figure')?.querySelector('pre')
    if (code) {
      try {
        await navigator.clipboard.writeText(code.textContent)
        button.setAttribute('title', '已复制')
        status.textContent = '代码已复制到剪贴板。'
      } catch {
        status.textContent = '无法访问剪贴板。'
      }
    }
  } else if (button.matches('[role="tab"]')) {
    const tabs = button
      .closest('[role="tablist"]')
      .querySelectorAll('[role="tab"]')
    for (const tab of tabs) {
      const active = tab === button
      tab.setAttribute('aria-selected', String(active))
      const panel = document.querySelector(
        `#${CSS.escape(tab.getAttribute('aria-controls'))}`
      )
      if (panel) panel.hidden = !active
    }
  } else if (button.matches('.content-toggle')) {
    const target = document.querySelector(
      `#${CSS.escape(button.getAttribute('aria-controls'))}`
    )
    target.hidden = !target.hidden
    button.setAttribute('aria-expanded', String(!target.hidden))
  }
})
