const $ = (s) => document.querySelector(s),
  all = (s) => [...document.querySelectorAll(s)]
const mobile = matchMedia('(max-width:760px)'),
  menu = $('[data-menu]'),
  side = $('.sidebar')
const dialog = $('dialog'),
  query = $('dialog input'),
  results = $('#results')
const base = location.origin
function toggleMenu(open) {
  side.classList.toggle('is-open', open)
  menu.setAttribute('aria-expanded', String(open))
  menu.setAttribute('aria-label', open ? '收起本页目录' : '打开本页目录')
  if (open) side.querySelector('[aria-current]')?.focus({ preventScroll: true })
}
menu.addEventListener('click', () =>
  toggleMenu(!side.classList.contains('is-open'))
)
mobile.addEventListener('change', () => toggleMenu(false))
const heads = all('article h2')
const links = all('.category-link')
const entries = heads.map((h) => [
  h.textContent,
  h.parentElement.textContent,
  `#${h.id}`,
])
function track() {
  const last =
    scrollY + innerHeight >= document.documentElement.scrollHeight - 2
  const target = heads.find((el) => `#${el.id}` === location.hash)
  const limit = mobile.matches ? 145 : 112
  let h =
    heads.findLast((el) => el.getBoundingClientRect().top <= limit) || heads[0]
  if (last) {
    h =
      target && target.getBoundingClientRect().top >= 75 ? target : heads.at(-1)
  }
  links.forEach((a) =>
    a.hash === `#${h.id}`
      ? a.setAttribute('aria-current', 'location')
      : a.removeAttribute('aria-current')
  )
}
addEventListener('hashchange', track)
addEventListener('scroll', track, { passive: true })
addEventListener('resize', track)
track()
function render() {
  results.replaceChildren()
  const key = query.value.trim().toLowerCase()
  const matches = entries
    .filter(([name, desc]) => `${name} ${desc}`.toLowerCase().includes(key))
    .sort(
      (a, b) =>
        Number(b[0].toLowerCase().includes(key)) -
        Number(a[0].toLowerCase().includes(key))
    )
  for (const [name, , url] of matches) {
    const a = document.createElement('a'),
      hint = document.createElement('small')
    a.href = url
    a.textContent = name
    hint.textContent = '关于 Nubase'
    a.append(hint)
    results.append(a)
  }
  if (!matches.length) {
    const p = document.createElement('p')
    p.textContent = '本页没有匹配的内容，请试试其他关键词。'
    results.append(p)
  }
  results.scrollTop = 0
}
function openSearch() {
  toggleMenu(false)
  query.value = ''
  render()
  dialog.showModal()
  query.focus()
}
all('[data-search]').forEach((b) => b.addEventListener('click', openSearch))
$('#dismiss').addEventListener('click', () => dialog.close())
query.addEventListener('input', render)
dialog.addEventListener('click', (e) => {
  if (e.target === dialog || e.target.closest('a')) dialog.close()
})
document.addEventListener('keydown', (e) => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    openSearch()
    return
  }
  if (e.key === 'Escape') {
    if (!dialog.open && side.classList.contains('is-open')) {
      toggleMenu(false)
      menu.focus()
    }
    $('.open').open = false
  }
  if (!dialog.open) return
  const list = all('#results a')
  if (!list.length) return
  if (e.key === 'Enter' && document.activeElement === query) {
    e.preventDefault()
    list[0].click()
  }
  if (['ArrowUp', 'ArrowDown'].includes(e.key)) {
    e.preventDefault()
    const i = list.indexOf(document.activeElement)
    ;(list[i + (e.key === 'ArrowDown' ? 1 : -1)] || query).focus()
  }
})
document.addEventListener('click', (e) => {
  if (
    !menu.contains(e.target) &&
    (!side.contains(e.target) || e.target.closest('a'))
  ) {
    toggleMenu(false)
  }
  if (!e.target.closest('.open summary')) $('.open').open = false
})
function markdown() {
  const clean = (text) => text.replaceAll(/\s+/g, ' ').trim()
  const out = ['# 关于 Nubase', clean($('.hero-content p').textContent)]
  function md(node) {
    if (node.nodeType === Node.TEXT_NODE) return node.textContent
    if (!(node instanceof HTMLElement)) return ''
    if (node.classList.contains('card-content')) {
      const title = clean(node.firstElementChild.textContent)
      return `**${title}** ${clean(node.lastElementChild.textContent)}`
    }
    if (node.classList.contains('step-grid')) {
      return Array.from(node.children, (item) => `- ${md(item)}`).join('\n')
    }
    const text = clean(Array.from(node.childNodes, md).join(''))
    if (node.tagName === 'A') return `[${text}](${node.href})`
    if (node.tagName === 'H2') return `## ${text}`
    return text
  }
  out.push(...all('article section > *,footer p').map(md))
  return `${out.join('\n\n')}\n`
}
let timer
function say(text) {
  clearTimeout(timer)
  const el = $('.toast')
  el.hidden = false
  el.textContent = text
  timer = setTimeout(() => (el.hidden = true), 2100)
}
async function copy(text, msg) {
  try {
    await navigator.clipboard.writeText(text)
    say(msg)
  } catch {
    const area = document.createElement('textarea')
    area.value = text
    area.style.cssText = 'position:fixed;top:0;opacity:0'
    document.body.append(area)
    area.select()
    let copied = false
    try {
      copied = document.execCommand('copy')
    } catch {
      // Some browsers disallow both clipboard APIs.
    } finally {
      area.remove()
    }
    say(copied ? msg : '复制受限，请下载 Markdown')
  }
}
$('#copy').addEventListener('click', () => copy(markdown(), '已复制 Markdown'))
$('#copyurl').addEventListener('click', () =>
  copy(`${base}/about${location.hash}`, '已复制页面链接')
)
$('#download').addEventListener('click', () => {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(
    new Blob([markdown()], { type: 'text/markdown;charset=utf-8' })
  )
  a.download = 'Nubase-项目介绍.md'
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 2000)
})
