/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
// Natural Earth land mask and longitude-based UTC columns from the landing page.
export function mountAuthMap(canvas: HTMLCanvasElement) {
  const backdrop = canvas.parentElement
  const context = canvas.getContext('2d')
  const mask = new Image()
  const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)')
  const base = document.createElement('canvas')
  const baseContext = base.getContext('2d')
  const dots: { x: number; y: number; radius: number }[] = []
  let pointer: { x: number; y: number } | null = null,
    frame = 0
  let pixelRatio = 1,
    width = 0,
    height = 0
  let maskPixels: Uint8ClampedArray

  if (!context || !baseContext || !backdrop) return
  const observer = new ResizeObserver(layout)
  function layout() {
    if (!baseContext || !backdrop) return
    if (!maskPixels || !backdrop.clientWidth || !backdrop.clientHeight) return
    width = backdrop.clientWidth
    height = backdrop.clientHeight
    pixelRatio = Math.min(devicePixelRatio, 2)
    canvas.width = base.width = Math.round(width * pixelRatio)
    canvas.height = base.height = Math.round(height * pixelRatio)
    baseContext.setTransform(pixelRatio, 0, 0, pixelRatio, 0, 0)
    const mapWidth = Math.max(width, height * 1.48)
    const mapHeight = Math.min(height, mapWidth * 0.55)
    const left = (width - mapWidth) / 2
    const top = Math.max(4, (height - mapHeight) / 2)
    const step = Math.max(6, Math.min(9, mapWidth / 175))
    baseContext.strokeStyle = 'rgba(114,144,170,.12)'
    baseContext.setLineDash([3, 4])
    baseContext.beginPath()
    for (let offset = -10; offset <= 10; offset += 2) {
      const x = left + (mapWidth * (offset + 12)) / 24
      baseContext.moveTo(x, 0)
      baseContext.lineTo(x, height)
    }
    baseContext.stroke()
    dots.length = 0
    for (let y = top + step / 2; y < top + mapHeight; y += step) {
      const row = Math.floor(((y - top) / mapHeight) * mask.height)
      for (let x = left + step / 2; x < left + mapWidth; x += step) {
        if (x < 0 || x > width) continue
        const u = (x - left) / mapWidth
        const column = Math.floor(u * mask.width)
        if (maskPixels[(row * mask.width + column) * 4] < 128) continue
        const shade =
          0.5 + 0.5 * Math.cos(2 * Math.PI * (u - 0.65) + (y / mapHeight) * 1.3)
        const radius = step * (0.16 + 0.15 * shade)
        const opacity = 0.15 + 0.37 * shade
        baseContext.fillStyle = `rgba(51,126,190,${opacity})`
        baseContext.beginPath()
        baseContext.arc(x, y, radius, 0, Math.PI * 2)
        baseContext.fill()
        dots.push({ x, y, radius })
      }
    }
    draw()
  }
  function draw() {
    if (!context) return
    frame = 0
    context.setTransform(1, 0, 0, 1, 0, 0)
    context.clearRect(0, 0, canvas.width, canvas.height)
    context.drawImage(base, 0, 0)
    if (!pointer || reducedMotion.matches) return
    context.setTransform(pixelRatio, 0, 0, pixelRatio, 0, 0)
    for (const dot of dots) {
      if (
        Math.abs(dot.x - pointer.x) > 100 ||
        Math.abs(dot.y - pointer.y) > 100
      ) {
        continue
      }
      const glow = Math.max(
        0,
        1 - Math.hypot(dot.x - pointer.x, dot.y - pointer.y) / 100
      )
      if (!glow) continue
      context.fillStyle = `rgba(20,131,224,${glow * 0.75})`
      context.beginPath()
      context.arc(dot.x, dot.y, dot.radius * (1 + 0.55 * glow), 0, 2 * Math.PI)
      context.fill()
    }
  }
  function redraw() {
    if (!frame) frame = requestAnimationFrame(draw)
  }
  const controller = new AbortController()
  const signal = controller.signal
  const screen = backdrop.parentElement
  if (!screen) return
  screen.addEventListener(
    'pointermove',
    (e) => {
      if (reducedMotion.matches) return
      const bounds = backdrop.getBoundingClientRect()
      pointer = { x: e.clientX - bounds.left, y: e.clientY - bounds.top }
      redraw()
    },
    { passive: true, signal }
  )
  function clearPointer() {
    pointer = null
    redraw()
  }
  screen.addEventListener('pointerleave', clearPointer, { signal })
  screen.addEventListener('pointercancel', clearPointer, { signal })
  reducedMotion.addEventListener('change', clearPointer, { signal })
  mask.addEventListener(
    'load',
    () => {
      const sampler = document.createElement('canvas')
      sampler.width = mask.width
      sampler.height = mask.height
      const reader = sampler.getContext('2d')
      if (!reader) return
      reader.drawImage(mask, 0, 0)
      maskPixels = reader.getImageData(0, 0, mask.width, mask.height).data
      observer.observe(backdrop)
      layout()
    },
    { signal }
  )
  mask.src = '/landing/assets/auth-land.png'
  return () => {
    observer.disconnect()
    controller.abort()
    cancelAnimationFrame(frame)
  }
}
