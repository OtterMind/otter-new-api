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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { Toaster } from '@/components/ui/sonner'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { SignUp } from '../sign-up'

async function renderSignUp(requireConsent = false) {
  const client = new QueryClient()
  client.setQueryData(STATUS_QUERY_KEY, {
    register_enabled: true,
    password_register_enabled: true,
    email_verification: false,
    turnstile_check: false,
    user_agreement_enabled: requireConsent,
  })
  const router = createRouter({
    routeTree: createRootRoute({ component: SignUp }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>
  )
  await screen.findByRole('heading', { level: 1, name: '创建账户' })
}

afterEach(() => {
  vi.restoreAllMocks()
  window.history.replaceState({}, '', '/')
})

it('submits trimmed invitation code entered in the sign-up form', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, message: '' } })

  await renderSignUp()

  await user.type(screen.getByLabelText('用户名'), 'newuser')
  await user.type(screen.getByLabelText('密码'), 'Password123')
  await user.type(screen.getByLabelText('确认密码'), 'Password123')
  await user.type(screen.getByLabelText('邀请码（可选）'), '  VIP-2026  ')
  await user.click(screen.getByRole('button', { name: '创建账户' }))

  await waitFor(() => {
    expect(post).toHaveBeenCalledWith(
      '/api/user/register',
      expect.objectContaining({
        username: 'newuser',
        password: 'Password123',
        invite_code: 'VIP-2026',
      }),
      expect.anything()
    )
  })
})

it('prefills invitation code from URL query parameter', async () => {
  window.history.replaceState({}, '', '/sign-up?invite_code=URL-VIP-99')

  await renderSignUp()

  const input = screen.getByLabelText('邀请码（可选）')
  await waitFor(() => {
    expect(input).toHaveValue('URL-VIP-99')
    expect(window.location.search).not.toContain('invite_code')
  })
})

it('removes only the invitation fragment and still requires consent', async () => {
  const user = userEvent.setup()
  window.history.replaceState({}, '', '/sign-up?lang=en#invite_code=JOIN2026')
  await renderSignUp(true)
  expect(screen.getByLabelText('邀请码（可选）')).toHaveValue('JOIN2026')
  expect(window.location.hash).toBe('')
  expect(window.location.search).toBe('?lang=en')
  const button = screen.getByRole('button', { name: '创建账户' })
  expect(button).toBeDisabled()
  await user.click(screen.getByRole('checkbox'))
  expect(button).toBeEnabled()
})

it('keeps Chinese registration and local navigation when the browser uses another language', async () => {
  await renderSignUp()
  expect(screen.getByRole('link', { name: '登录' })).toHaveAttribute(
    'href',
    '/sign-in'
  )
  expect(screen.getByRole('link', { name: '← 返回主页' })).toHaveAttribute(
    'href',
    '/'
  )
  expect(screen.getByRole('link', { name: /API 文档/ })).toHaveAttribute(
    'href',
    '/docs/zh-CN/'
  )
  expect(screen.getByRole('main').closest('[lang]')).toHaveAttribute(
    'lang',
    'zh-CN'
  )
})
