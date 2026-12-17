const particleInstances = new WeakMap()

function startParticles(canvas) {
  const running = particleInstances.get(canvas)
  if (running) return running
  const context = canvas.getContext('2d')
  const section = canvas.closest('[data-particle-region], section')
  if (!context || !section) return

  const closing = canvas.classList.contains('closing-particles')
  const documentation = canvas.classList.contains('docs-particles')

  const lifecycle = new AbortController()
  const { signal } = lifecycle
  const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)')
  const pointer = {
    x: 0,
    y: 0,
    targetX: 0,
    targetY: 0,
    strength: 0,
    inside: false,
  }
  let ripple = null
  const opacityLevels = [0.14, 0.26, 0.42, 0.59, 0.79, 1]
  let grid = []
  let width = 0
  let height = 0
  let spacing = 7
  let palette
  let compact = false
  let visible = false
  let frame = 0
  let lastFrame = 0
  let time = 0

  function smooth(start, end, value) {
    const unit = Math.max(0, Math.min(1, (value - start) / (end - start)))
    return unit * unit * (3 - 2 * unit)
  }

  function draw() {
    if (!width || !height) return
    const paths = opacityLevels.map(() => new Path2D())
    const radius = Math.min(154, width * 0.29)
    const pulse = ripple
    for (const column of grid) {
      const { x, u, envelope, legibility, dots } = column
      let baseline = compact ? 0.83 - 0.6 * u : 1.21 - 1.03 * u
      if (closing) baseline = 0.48
      const center =
        baseline +
        0.085 * Math.sin(u * 9.5 - time * 0.8) +
        0.044 * Math.cos(u * 17 + time * 0.75)
      const thickness =
        0.079 + 0.058 * Math.sin(u * 6.3 - 2.1 + time * 0.42) ** 2
      const second = center + 0.14 + 0.04 * Math.sin(u * 16 + time)
      const fine = 0.027 * Math.sin(u * 39 + time * 1.3)
      const px = x - pointer.x
      const pulseX = pulse ? x - pulse.x : 0
      for (const dot of dots) {
        const firstBand = (dot.v - center) / thickness
        const secondBand = (dot.v - second) / (thickness * 0.68)
        const contour = (dot.v - center + fine + 0.05) / 0.029
        const current =
          envelope *
          (0.92 * Math.exp(-firstBand * firstBand) +
            0.33 * Math.exp(-secondBand * secondBand) +
            0.23 * Math.exp(-contour * contour))
        let xOffset = 0
        let yOffset = 0
        let interaction = 0
        const py = dot.y - pointer.y
        if (
          pointer.strength > 0.005 &&
          Math.abs(px) < radius &&
          Math.abs(py) < radius
        ) {
          const distance = Math.hypot(px, py)
          const proximity = (1 - smooth(0, radius, distance)) * pointer.strength
          const push =
            proximity * (18 + 6 * Math.sin(distance * 0.07 - time * 5))
          const angle = Math.atan2(py, px)
          xOffset += Math.cos(angle) * push - Math.sin(angle) * proximity * 6
          yOffset += Math.sin(angle) * push + Math.cos(angle) * proximity * 6
          interaction += proximity * 0.7
        }
        if (pulse) {
          const age = time - pulse.time
          const pulseY = dot.y - pulse.y
          const distance = Math.hypot(pulseX, pulseY)
          const band = Math.max(0, 1 - Math.abs(distance - age * 255) / 21)
          interaction += band * Math.max(0, 1 - age / 0.67) * 0.75
        }
        const density = Math.min(
          1,
          Math.max(0, (current + interaction + dot.grain * 0.115) * legibility)
        )
        if (density < 0.07) continue
        const level = Math.min(
          opacityLevels.length - 1,
          Math.floor(density * opacityLevels.length)
        )
        const size = spacing * Math.min(0.82, 0.115 + 0.71 * density)
        paths[level].rect(
          x + xOffset - size / 2,
          dot.y + yOffset - size / 2,
          size,
          size
        )
      }
    }
    context.clearRect(0, 0, width, height)
    context.fillStyle = palette
    for (let i = 0; i < paths.length; i += 1) {
      context.globalAlpha = opacityLevels[i]
      context.fill(paths[i])
    }
    context.globalAlpha = 1
    if (documentation && !section.hasAttribute('data-particles-ready')) {
      section.setAttribute('data-particles-ready', '')
    }
  }

  function animate(timestamp) {
    const delta = lastFrame ? (timestamp - lastFrame) / 1000 : 0.03
    if (delta >= 0.026) {
      lastFrame = timestamp
      time += Math.min(delta, 0.055)
      const mix = Math.min(1, delta * 13)
      pointer.x += (pointer.targetX - pointer.x) * mix
      pointer.y += (pointer.targetY - pointer.y) * mix
      pointer.strength += ((pointer.inside ? 1 : 0) - pointer.strength) * mix
      if (ripple && time - ripple.time >= 0.68) ripple = null
      draw()
    }
    frame = requestAnimationFrame(animate)
  }

  function syncMotion() {
    cancelAnimationFrame(frame)
    lastFrame = 0
    if (reducedMotion.matches) {
      pointer.strength = 0
      ripple = null
      draw()
    } else if (visible && !document.hidden) {
      frame = requestAnimationFrame(animate)
    }
  }

  function readPalette() {
    palette = getComputedStyle(canvas)
      .getPropertyValue('--particle-color')
      .trim()
  }

  function resize() {
    const bounds = canvas.getBoundingClientRect()
    width = bounds.width
    height = bounds.height
    compact = width < 650
    spacing = compact ? 7 : Math.max(7, Math.round(width / 211))
    // Sample the homepage wave across a taller field and crop it into the documentation hero.
    const aspect = compact ? 0.64 : 0.47
    const waveHeight = documentation ? Math.max(height, width * aspect) : height
    const cropTop = (waveHeight - height) * 0.38
    const pixelRatio = Math.min(devicePixelRatio, 1.5)
    canvas.width = Math.round(width * pixelRatio)
    canvas.height = Math.round(height * pixelRatio)
    context.setTransform(pixelRatio, 0, 0, pixelRatio, 0, 0)
    grid = []
    let i = 0
    for (let x = spacing / 2; x < width; x += spacing) {
      const fraction = x / width
      const u = closing ? 0.5 + Math.abs(fraction - 0.5) : fraction
      const dots = []
      let j = 0
      for (let y = spacing / 2; y < height; y += spacing) {
        const grain = (((i * 73) ^ (j * 127)) % 23) / 22 - 0.5
        dots.push({ y, v: (y + cropTop) / waveHeight, grain })
        j += 1
      }
      const envelope = closing
        ? 0.56 * smooth(0.59, 0.86, u)
        : smooth(compact ? 0.04 : 0.23, compact ? 0.42 : 0.62, u)
      let legibility = 0.21 + 0.79 * smooth(0.31, 0.64, u)
      if (closing) legibility = 0.56 + 0.34 * smooth(0.53, 0.86, u)
      else if (compact) legibility = 0.25 + 0.65 * smooth(0.33, 1, u)
      grid.push({ x, u, envelope, legibility, dots })
      i += 1
    }
    readPalette()
    draw()
  }

  function movePointer(event) {
    if (reducedMotion.matches) return
    const bounds = canvas.getBoundingClientRect()
    pointer.targetX = event.clientX - bounds.left
    pointer.targetY = event.clientY - bounds.top
    if (!pointer.inside && pointer.strength < 0.08) {
      pointer.x = pointer.targetX
      pointer.y = pointer.targetY
    }
    pointer.inside = true
  }

  section.addEventListener('pointermove', movePointer, {
    passive: true,
    signal,
  })
  section.addEventListener(
    'pointerdown',
    (event) => {
      if (reducedMotion.matches || event.target.closest('a, button')) return
      movePointer(event)
      ripple = { x: pointer.targetX, y: pointer.targetY, time }
    },
    { passive: true, signal }
  )
  const clearPointer = () => {
    pointer.inside = false
  }
  section.addEventListener('pointerleave', clearPointer, { signal })
  section.addEventListener('pointercancel', clearPointer, { signal })
  section.addEventListener(
    'pointerup',
    (event) => {
      if (event.pointerType !== 'mouse') clearPointer()
    },
    { signal }
  )
  const sizeObserver = new ResizeObserver(resize)
  sizeObserver.observe(canvas)
  const visibilityObserver = new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting
    if (!visible) clearPointer()
    syncMotion()
  })
  visibilityObserver.observe(canvas)
  const themeObserver = new MutationObserver(() => {
    readPalette()
    draw()
  })
  themeObserver.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['data-theme'],
  })
  reducedMotion.addEventListener('change', syncMotion, { signal })
  document.addEventListener('visibilitychange', syncMotion, { signal })
  const dispose = () => {
    cancelAnimationFrame(frame)
    lifecycle.abort()
    sizeObserver.disconnect()
    visibilityObserver.disconnect()
    themeObserver.disconnect()
    particleInstances.delete(canvas)
    if (documentation) section.removeAttribute('data-particles-ready')
  }
  particleInstances.set(canvas, dispose)
  resize()
  return dispose
}

document
  .querySelectorAll('.hero-particles, .closing-particles, .docs-particles')
  .forEach(startParticles)
