const ui = JSON.parse(document.querySelector('#ui-strings').textContent)
const contactForm = document.querySelector('.contact-form')
const button = contactForm.querySelector('.form-button')
const status = contactForm.querySelector('[role=status]')
const label = button.textContent
let attempt

contactForm.addEventListener('submit', async (event) => {
  event.preventDefault()
  if (button.disabled) return

  const data = new FormData(contactForm)
  const fields = Object.fromEntries(
    ['name', 'company', 'email', 'role', 'details'].map((key) => [
      key,
      String(data.get(key) ?? '').trim(),
    ])
  )
  if (['name', 'company', 'email', 'details'].some((key) => !fields[key])) {
    status.textContent = ui.required
    return
  }

  const payload = {
    ...fields,
    topics: data.getAll('topics'),
    locale: document.documentElement.lang,
  }
  const signature = JSON.stringify(payload)
  button.disabled = true
  button.textContent = ui.sending
  status.textContent = ''
  try {
    if (attempt?.signature !== signature) {
      attempt = { signature, id: crypto.randomUUID() }
    }
    const response = await fetch(contactForm.action, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...payload, id: attempt.id }),
      signal: AbortSignal.timeout(15000),
    })
    if (!response.ok || (await response.json()).accepted !== true) {
      throw new Error('Submission declined')
    }
    contactForm.reset()
    attempt = undefined
    status.textContent = ui.sent
  } catch {
    status.textContent = ui.failed
  } finally {
    button.textContent = label
    button.disabled = false
  }
})
