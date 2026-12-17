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
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

import { expect, it } from 'vitest'

const root = join(process.cwd(), 'public')
const read = (path: string) => readFileSync(join(root, path), 'utf8')

it('serves Chinese documents and their search targets from the build', () => {
  const entries: [string, string, string, [string, string][]][] = JSON.parse(
    read('docs/zh-CN/search-index.json')
  )
  expect(entries.map((entry) => entry[2])).toContain('/docs/zh-CN/')
  for (const [, , route, sections] of entries) {
    expect(route).toMatch(/^\/docs\/zh-CN\//)
    const doc = new DOMParser().parseFromString(
      read(`${route}index.html`),
      'text/html'
    )
    expect(doc.documentElement.dataset.docRoute).toBe(route)
    expect(doc.documentElement.lang).toBe('zh-CN')
    expect(doc.querySelector('[hreflang], .language-picker')).toBeNull()
    for (const [id] of sections) {
      expect(doc.querySelector(`[id="${id}"]`), route).not.toBeNull()
    }
    for (const a of doc.querySelectorAll<HTMLAnchorElement>(
      'a[href^="/docs/"]'
    )) {
      const url = new URL(a.href, document.baseURI)
      expect(
        existsSync(join(root, url.pathname, 'index.html')),
        url.pathname
      ).toBe(true)
    }
  }
})

it('links the public pages to local assets and real account routes', () => {
  for (const file of ['home', 'contact']) {
    const page = new DOMParser().parseFromString(
      read(`landing/${file}.html`),
      'text/html'
    )
    expect(page.documentElement.lang).toBe('zh-CN')
    expect(page.querySelector('[hreflang], .language-picker')).toBeNull()
    for (const href of ['/sign-in', '/contact', '/docs/zh-CN/']) {
      expect(page.querySelector(`a[href="${href}"]`)).not.toBeNull()
    }
    for (const asset of page.querySelectorAll(
      'script[src], img[src],link[rel=stylesheet]'
    )) {
      const path = asset.getAttribute('src') ?? asset.getAttribute('href') ?? ''
      expect(path).toMatch(/^\/landing\//)
      expect(existsSync(join(root, path)), path).toBe(true)
    }
  }
})
