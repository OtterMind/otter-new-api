// Keep referral attribution when entry to the site bypasses the SPA.
const referral = new URLSearchParams(location.search).get('aff')?.trim()
if (referral) {
  try {
    localStorage.setItem('aff', referral)
  } catch {
    // Browsers may disable storage.
  }
}

const ui = JSON.parse(document.querySelector('#ui-strings').textContent)
const filters = [...document.querySelectorAll('[data-filter]')]
const cards = [...document.querySelectorAll('.model-card')]
const emptyModels = document.querySelector('.empty-models')
const modelCount = document.querySelector('#model-count')
let activeFilter = 'all'
let activeProvider = ''
let filterAnimation
const modelGrid = document.querySelector('.model-grid')
const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)')

function applyModelFilters() {
  let count = 0
  for (const card of cards) {
    const matchesFilter =
      activeFilter === 'all' || card.dataset.kind === activeFilter
    const matchesProvider =
      !activeProvider || card.dataset.vendor === activeProvider
    card.hidden = !matchesFilter || !matchesProvider
    if (!card.hidden) count += 1
  }
  emptyModels.hidden = count > 0
  modelCount.textContent = count ? ui.count.replace('{n}', count) : ui.none
}

function selectFilter(kind, provider = '') {
  const changed = activeFilter !== kind || activeProvider !== provider
  activeFilter = kind
  activeProvider = provider
  filters.forEach((button) =>
    button.setAttribute('aria-pressed', button.dataset.filter === kind)
  )
  positionLens(activeButton())
  applyModelFilters()
  if (changed && !reducedMotion.matches) {
    filterAnimation?.cancel()
    filterAnimation = modelGrid.animate(
      [
        { opacity: 0.48, transform: 'translateY(5px)' },
        { opacity: 1, transform: 'translateY(0)' },
      ],
      { duration: 250, easing: 'ease-out' }
    )
  }
}

filters.forEach((button) =>
  button.addEventListener('click', () => selectFilter(button.dataset.filter))
)
document.querySelectorAll('[data-provider]').forEach((link) => {
  link.addEventListener('click', () =>
    selectFilter('all', link.dataset.provider)
  )
})
document.querySelectorAll('[data-case-filter]').forEach((link) => {
  link.addEventListener('click', () => selectFilter(link.dataset.caseFilter))
})
applyModelFilters()

const filterTrack = document.querySelector('.filters')
const filterLens = filterTrack.querySelector('.filter-lens')
let lensAnimation
let drag
let suppressFilterClick = false

function filterBox(button) {
  return {
    x: button.offsetLeft,
    y: button.offsetTop,
    w: button.offsetWidth,
    h: button.offsetHeight,
  }
}

function lensFrame({ x, y, w, h }, scaleY = 1) {
  return {
    transform: `translate3d(${x}px, ${y}px, 0) scaleY(${scaleY})`,
    width: `${w}px`,
    height: `${h}px`,
  }
}

function activeButton() {
  return filters.find((button) => button.dataset.filter === activeFilter)
}

function positionLens(button, animate = true) {
  const trackBox = filterTrack.getBoundingClientRect()
  const glassBox = filterLens.getBoundingClientRect()
  const from = {
    x: glassBox.left - trackBox.left - filterTrack.clientLeft,
    y: glassBox.top - trackBox.top - filterTrack.clientTop,
    w: glassBox.width,
    h: filterLens.offsetHeight,
  }
  const to = filterBox(button)
  lensAnimation?.cancel()
  Object.assign(filterLens.style, lensFrame(to))
  filterTrack.classList.add('glass-ready')
  const distance = to.x - from.x
  if (!animate || reducedMotion.matches || !from.w || Math.abs(distance) < 1) {
    return
  }
  const overshoot = Math.sign(distance) * Math.min(7, Math.abs(distance) * 0.12)
  lensAnimation = filterLens.animate(
    [
      { ...lensFrame(from), offset: 0 },
      {
        ...lensFrame(
          {
            ...to,
            x: to.x - distance * 0.25,
            w: to.w + Math.min(16, Math.abs(distance) * 0.065),
          },
          0.82
        ),
        offset: 0.39,
      },
      { ...lensFrame({ ...to, x: to.x + overshoot }, 1.06), offset: 0.71 },
      {
        ...lensFrame({ ...to, x: to.x - overshoot * 0.22 }, 0.97),
        offset: 0.88,
      },
      { ...lensFrame(to), offset: 1 },
    ],
    { duration: 490, easing: 'cubic-bezier(.2, .68, .29, 1)' }
  )
}

filterTrack.addEventListener('pointerdown', (event) => {
  suppressFilterClick = false
  const button = event.target.closest('button[aria-pressed="true"]')
  if (!button || !event.isPrimary || event.button !== 0) return
  drag = {
    id: event.pointerId,
    startX: event.clientX,
    box: filterBox(button),
    moved: false,
  }
})

filterTrack.addEventListener('pointermove', (event) => {
  if (!drag || drag.id !== event.pointerId) return
  const offset = event.clientX - drag.startX
  if (!drag.moved && Math.abs(offset) < 5) return
  if (!drag.moved) {
    drag.moved = true
    filterTrack.setPointerCapture(event.pointerId)
    filterTrack.classList.add('is-dragging')
    lensAnimation?.cancel()
  }
  const last = filterBox(filters.at(-1))
  const first = filterBox(filters[0])
  const min = Math.min(first.x, last.x)
  drag.x = Math.max(
    min,
    Math.min(
      Math.max(first.x + first.w, last.x + last.w) - drag.box.w,
      drag.box.x + offset
    )
  )
  Object.assign(
    filterLens.style,
    lensFrame({ ...drag.box, x: drag.x }, reducedMotion.matches ? 1 : 0.91)
  )
})

function finishFilterDrag(event) {
  if (!drag || drag.id !== event.pointerId) return
  const ended = drag
  drag = null
  if (!ended.moved) return
  filterTrack.classList.remove('is-dragging')
  if (event.type !== 'pointerup') {
    positionLens(activeButton())
    return
  }
  const center = ended.x + ended.box.w / 2
  const nearest = filters.reduce((best, candidate) => {
    const distance = (button) => {
      const { x, w } = filterBox(button)
      return Math.abs(center - x - w / 2)
    }
    return distance(candidate) < distance(best) ? candidate : best
  })
  suppressFilterClick = true
  selectFilter(nearest.dataset.filter)
}

filterTrack.addEventListener('pointerup', finishFilterDrag)
filterTrack.addEventListener('pointercancel', finishFilterDrag)
filterTrack.addEventListener('lostpointercapture', finishFilterDrag)
filterTrack.addEventListener(
  'click',
  (event) => {
    if (suppressFilterClick && event.detail > 0) {
      suppressFilterClick = false
      event.stopPropagation()
    }
  },
  true
)
filterTrack.addEventListener('keydown', (event) => {
  const index = filters.indexOf(event.target)
  if (index < 0) return
  const forward = document.dir === 'rtl' ? -1 : 1
  const next = {
    ArrowLeft: (index + filters.length - forward) % filters.length,
    ArrowRight: (index + filters.length + forward) % filters.length,
    Home: 0,
    End: filters.length - 1,
  }[event.key]
  if (next === undefined) return
  event.preventDefault()
  filters[next].focus()
  selectFilter(filters[next].dataset.filter)
})

positionLens(activeButton(), false)
new ResizeObserver(() => {
  if (!drag?.moved) positionLens(activeButton(), false)
}).observe(filterTrack)

const revealTargets = [
  document.querySelector('.case-grid'),
  document.querySelector('.closing-content'),
]
const revealObserver = new IntersectionObserver(
  (entries) => {
    for (const entry of entries) {
      if (!entry.isIntersecting) continue
      revealObserver.unobserve(entry.target)
      if (reducedMotion.matches) continue
      const children = entry.target.querySelectorAll('.case-card')
      const targets = children.length ? children : entry.target.children
      const offset = children.length ? 60 : 24
      ;[...targets].forEach((target, index) => {
        target.animate(
          [
            { opacity: 0, transform: `translateY(${offset}px)` },
            { opacity: 1, transform: 'translateY(0)' },
          ],
          {
            duration: 520,
            delay: 60 * index,
            easing: 'cubic-bezier(.16, 1, .3, 1)',
            fill: 'backwards',
          }
        )
      })
    }
  },
  { threshold: 0.12 }
)
revealTargets.forEach((target) => revealObserver.observe(target))

const codeWindow = document.querySelector('#code-window')
const steps = [...document.querySelectorAll('[data-step]')]
const stepImages = [...codeWindow.querySelectorAll('[data-step-image]')]
const captions = ui.captions
steps.forEach((step, index) => {
  step.addEventListener('click', () => {
    steps.forEach((item) => item.setAttribute('aria-pressed', item === step))
    stepImages.forEach((image) => {
      image.hidden = image.dataset.stepImage !== step.dataset.step
    })
    document.querySelector('#step-caption').textContent = captions[index]
    copyExample.hidden = index !== 0
  })
})

const toast = document.querySelector('.toast')
let toastTimeout
function showToast(message) {
  clearTimeout(toastTimeout)
  toast.textContent = message
  toast.hidden = false
  toastTimeout = setTimeout(() => {
    toast.hidden = true
  }, 2300)
}

async function copyText(text, successMessage) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
    } else {
      const input = document.createElement('textarea')
      const previousFocus = document.activeElement
      input.value = text
      input.style.cssText = 'position:fixed;left:-10000px'
      document.body.append(input)
      input.select()
      const copied = document.execCommand('copy')
      input.remove()
      previousFocus?.focus()
      if (!copied) throw new Error('Copy unavailable')
    }
    showToast(successMessage)
    return true
  } catch {
    showToast(ui.failed)
    return false
  }
}

const copyExample = document.querySelector('#copy-example')
let copyFeedbackTimeout
copyExample.addEventListener('click', async () => {
  const request = document.querySelector('#request-text').content.textContent
  if (await copyText(request, ui.copiedCurl)) {
    const icon = copyExample.querySelector('use')
    const label = copyExample.querySelector('span')
    icon.setAttribute('href', '#i-check')
    label.textContent = ui.copied
    clearTimeout(copyFeedbackTimeout)
    copyFeedbackTimeout = setTimeout(() => {
      icon.setAttribute('href', '#i-copy')
      label.textContent = ui.copy
    }, 1700)
  }
})
