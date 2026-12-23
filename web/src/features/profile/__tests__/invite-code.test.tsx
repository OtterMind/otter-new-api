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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import { InviteCodeCard } from '../components/invite-code-card'
import { useProfile } from '../hooks'

const member = {
  id: 12,
  username: 'member',
  group: 'default',
  role: ROLE.USER,
  status: 1,
}

function ProfileGroup() {
  const { profile, refreshProfile } = useProfile()
  return (
    <>
      <span>{profile?.group}</span>
      <InviteCodeCard profile={profile} onApplied={refreshProfile} />
    </>
  )
}

function renderProfile(profile: AuthUser = member) {
  useAuthStore.getState().auth.setUser(profile)
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: profile },
  })
  const client = new QueryClient()
  client.setQueryData(['user-models'], ['previous'])
  render(
    <QueryClientProvider client={client}>
      <ProfileGroup />
    </QueryClientProvider>
  )
  return client
}

afterEach(() => {
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

it.each([
  { ...member, role: ROLE.ADMIN },
  { ...member, role: ROLE.SUPER_ADMIN },
  { ...member, group: 'vip' },
  { ...member, status: 2 },
])(
  'hides the code field for ineligible accounts ($role, $group, $status)',
  async (profile) => {
    renderProfile(profile)
    await screen.findByText(profile.group)
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
  }
)

it('rejects malformed codes and lets the user cancel before submitting', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post')
  renderProfile()
  const input = await screen.findByRole('textbox', { name: 'Invitation Code' })
  const apply = screen.getByRole('button', { name: 'Apply' })
  expect(apply).toBeDisabled()
  await user.type(input, 'bad!{Enter}')
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Invalid or unavailable invitation code'
  )
  expect(input).toHaveAttribute('aria-invalid', 'true')
  await user.clear(input)
  await user.type(input, 'valid-code{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Cancel' }))
  expect(input).toHaveValue('valid-code')
  expect(post).not.toHaveBeenCalled()
})

it('keeps rejected codes editable and updates the profile and model catalog after confirmation', async () => {
  const user = userEvent.setup()
  let complete!: () => void
  const request = new Promise<void>((resolve) => {
    complete = resolve
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: {
        success: false,
        message: 'Invalid or unavailable invitation code',
      },
    })
    .mockImplementationOnce(async () => {
      await request
      return { data: { success: true, data: { group: 'vip' } } }
    })
  const client = renderProfile()
  const input = await screen.findByRole('textbox', { name: 'Invitation Code' })
  await user.type(input, 'missing{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Continue' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Invalid or unavailable invitation code'
  )
  expect(input).toBeEnabled()
  expect(useAuthStore.getState().auth.user?.group).toBe('default')
  await user.clear(input)
  await user.type(input, '  vip-2026  {Enter}')
  const confirm = await screen.findByRole('button', { name: 'Continue' })
  await user.click(confirm)
  await waitFor(() => expect(confirm).toBeDisabled())
  expect(post).toHaveBeenLastCalledWith('/api/user/self/invite_code', {
    invite_code: 'vip-2026',
  })
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { ...member, group: 'vip' } },
  })
  complete()
  await screen.findByText('vip')
  expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
  expect(useAuthStore.getState().auth.user?.group).toBe('vip')
  expect(client.getQueryState(['user-models'])?.isInvalidated).toBe(true)
})
