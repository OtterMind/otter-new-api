export function mountFooter(footer) {
  const controller = new AbortController()
  const signal = controller.signal
  const watermark = footer.querySelector('.footer-word span')
  function fitWordmark() {
    watermark.style.transform = 'none'
    const width = watermark.getBoundingClientRect().width
    if (width) {
      watermark.style.transform = `scaleX(${watermark.parentElement.clientWidth / width})`
    }
  }
  const wordSize = new ResizeObserver(fitWordmark)
  wordSize.observe(watermark.parentElement)

  const reduced = matchMedia('(prefers-reduced-motion: reduce)')
  function createHand(canvas) {
    const ctx = canvas.getContext('2d')
    if (!ctx) return
    const right = canvas.dataset.hand === 'right'
    const source = new Image()
    let width,
      height,
      cell,
      box,
      points = []
    let visible = false,
      started = null,
      frame = 0
    let pointer = null,
      lift = 0,
      mouseX = 0,
      mouseY = 0
    function resize() {
      if (!source.naturalWidth) return
      width = canvas.clientWidth
      height = canvas.clientHeight
      if (!width || !height) return
      const ratio = Math.min(devicePixelRatio, 1.5)
      canvas.width = Math.round(width * ratio)
      canvas.height = Math.round(height * ratio)
      ctx.setTransform(ratio, 0, 0, ratio, 0, 0)
      const compact = footer.clientWidth <= 720
      const scale = compact
        ? Math.min(width / source.width, height / source.height)
        : (width * 0.7) / source.width
      const w = source.width * scale,
        h = source.height * scale
      // Align the visible hand, accounting for the transparent space in each image.
      const y = compact
        ? (height - h) / 2
        : height * (right ? 0.41 : 0.32) - h * (right ? 0.556 : 0.424)
      box = { x: right ? width - w : 0, y, w, h }
      cell = Math.max(3.5, Math.min(10, w / 78))
      const grid = document.createElement('canvas')
      grid.width = Math.max(1, Math.round(w / cell))
      grid.height = Math.max(1, Math.round(h / cell))
      const g = grid.getContext('2d')
      g.drawImage(source, 0, 0, grid.width, grid.height)
      const pixels = g.getImageData(0, 0, grid.width, grid.height).data
      points = []
      const glyphs = '.:;+x*#%@'
      for (let j = 0; j < grid.height; j++) {
        for (let i = 0; i < grid.width; i++) {
          const k = (j * grid.width + i) * 4
          if (pixels[k + 3] < 85) continue
          const tone = pixels[k + 1] / 255
          const delay =
            0.65 * (right ? 1 - i / grid.width : i / grid.width) +
            (0.18 * j) / grid.height
          points.push({
            x: box.x + ((i + 0.5) * w) / grid.width,
            y: box.y + ((j + 0.5) * h) / grid.height,
            tone,
            delay,
            glyph:
              glyphs[
                Math.min(glyphs.length - 1, Math.floor(tone * glyphs.length))
              ],
            color: `hsl(${215 - 15 * tone} 97% ${26 + 53 * tone}%)`,
          })
        }
      }
      requestDraw()
    }
    function draw(now) {
      frame = 0
      if (!visible || !box || document.hidden) return
      started ??= now
      const progress = reduced.matches ? 1 : Math.min(1, (now - started) / 2800)
      const target = !reduced.matches && pointer ? 1 : 0
      lift += (target - lift) * 0.15
      if (pointer) {
        mouseX += (pointer.x - mouseX) * 0.22
        mouseY += (pointer.y - mouseY) * 0.22
      }
      const dx = (mouseX / width - 0.5) * 19 * lift,
        dy = (mouseY / height - 0.5) * 15 * lift
      ctx.clearRect(0, 0, width, height)
      ctx.font = `bold ${cell * 1.18}px monospace`
      ctx.textAlign = 'center'
      ctx.textBaseline = 'middle'
      for (const p of points) {
        const alpha = Math.min(1, Math.max(0, (progress - p.delay) * 7))
        if (!alpha) continue
        ctx.globalAlpha = alpha
        ctx.fillStyle = p.color
        ctx.fillText(p.glyph, p.x + dx * p.tone, p.y + dy * p.tone)
      }
      ctx.globalAlpha = 1
      if (lift > 0.015 && progress === 1) {
        const radius = Math.min(84, width * 0.2) * lift
        ctx.save()
        ctx.beginPath()
        ctx.arc(mouseX, mouseY, radius, 0, 2 * Math.PI)
        ctx.clip()
        ctx.globalAlpha = lift * 0.85
        ctx.drawImage(source, box.x + dx * 0.6, box.y + dy * 0.6, box.w, box.h)
        ctx.restore()
      }
      if (
        progress < 1 ||
        Math.abs(lift - target) > 0.004 ||
        (pointer &&
          Math.abs(pointer.x - mouseX) + Math.abs(pointer.y - mouseY) > 0.3)
      ) {
        requestDraw()
      }
    }
    function requestDraw() {
      if (!signal.aborted && visible && !frame && !document.hidden) {
        frame = requestAnimationFrame(draw)
      }
    }
    footer.addEventListener(
      'pointermove',
      (e) => {
        const r = canvas.getBoundingClientRect()
        const x = e.clientX - r.left,
          y = e.clientY - r.top
        pointer =
          x >= 0 && x <= width && y >= 0 && y <= height ? { x, y } : null
        requestDraw()
      },
      { passive: true, signal }
    )
    function release() {
      pointer = null
      requestDraw()
    }
    footer.addEventListener('pointerleave', release, { signal })
    footer.addEventListener('pointercancel', release, { signal })
    footer.addEventListener(
      'pointerup',
      (e) => {
        if (e.pointerType !== 'mouse') release()
      },
      { signal }
    )
    reduced.addEventListener('change', requestDraw, { signal })
    document.addEventListener('visibilitychange', requestDraw, { signal })
    const viewport = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting
      requestDraw()
    })
    viewport.observe(footer)
    const size = new ResizeObserver(resize)
    size.observe(canvas)
    signal.addEventListener('abort', () => {
      viewport.disconnect()
      size.disconnect()
      cancelAnimationFrame(frame)
    })
    source.addEventListener('load', resize, { signal })
    source.src = `/landing/assets/footer-${canvas.dataset.hand}.png`
  }
  footer.querySelectorAll('[data-hand]').forEach(createHand)

  return () => {
    controller.abort()
    wordSize.disconnect()
  }
}
