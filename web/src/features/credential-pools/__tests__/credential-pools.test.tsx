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
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { normalizeCredentialPoolsData } from '../api'
import { CredentialPools } from '../index'
import {
  buildSlotActionPayload,
  buildVersionActionPayload,
  getSlotActionAvailability,
  getVersionActionAvailability,
  parseSlotWeight,
} from '../lib/pool-helpers'
import type { CredentialPool, CredentialPoolsData } from '../types'

const tIdentity = ((key: string) => key) as unknown as Parameters<
  typeof getSlotActionAvailability
>[3]

function createFixturePools(): CredentialPool[] {
  return [
    {
      id: 10,
      pool_key: 'openai-us-east-primary-very-long-credential-pool-key',
      provider: 'openai',
      region: 'us-east-1',
      scope: 'prod',
      status: 'active',
      revision: 7,
      allowed_origins: ['https://api.openai.com'],
      allowed_models: ['gpt-4.1', 'gpt-4o-mini'],
      channels: [
        {
          id: 101,
          name: 'OpenAI Auto Channel',
          models: ['gpt-4.1', 'gpt-4o-mini'],
          routing_state: 'active',
          fixed_slot_id: 0,
        },
        {
          id: 102,
          name: 'OpenAI Dedicated Channel',
          models: ['gpt-4.1'],
          routing_state: 'active',
          fixed_slot_id: 21,
        },
      ],
      slots: [
        {
          id: 21,
          slot_key: 'slot-01',
          account_ref: 'acct-alpha',
          label: 'Primary key slot',
          weight: 60,
          state: 'active',
          active_version_id: 302,
          rotation_ready: true,
          versions: [
            {
              id: 302,
              version: 2,
              state: 'active',
              verified_at: 1710000100,
              created_at: 1710000000,
              health: [
                {
                  scope_type: 'slot',
                  state: 'cooldown',
                  reason: 'Upstream 429 rate limit',
                  until_at: 1710003600,
                },
              ],
            },
            {
              id: 301,
              version: 1,
              state: 'draining',
              verified_at: 1709000000,
              created_at: 1708000000,
              health: [],
            },
          ],
        },
        {
          id: 22,
          slot_key: 'slot-02',
          account_ref: 'acct-beta',
          label: 'Standby slot',
          weight: 40,
          state: 'draining',
          active_version_id: 303,
          rotation_ready: false,
          versions: [
            {
              id: 303,
              version: 1,
              state: 'retired',
              verified_at: 0,
              created_at: 1707000000,
              health: [],
            },
          ],
        },
      ],
    },
    {
      id: 11,
      pool_key: 'anthropic-eu',
      provider: 'anthropic',
      region: 'eu-west-1',
      scope: 'prod',
      status: 'draining',
      revision: 3,
      allowed_origins: ['https://api.anthropic.com'],
      allowed_models: ['claude-sonnet-4'],
      channels: [],
      slots: [],
    },
  ]
}

function createFixtureData(
  overrides: Partial<CredentialPoolsData> = {}
): CredentialPoolsData {
  return {
    enabled: true,
    health_enforce: false,
    safe_retry: true,
    pools: createFixturePools(),
    ...overrides,
  }
}

function renderPage() {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  return {
    client,
    ...render(
      <QueryClientProvider client={client}>
        <CredentialPools />
      </QueryClientProvider>
    ),
  }
}

function mockPoolsAndVerification(
  getData: () => CredentialPoolsData,
  proofToken = 'proof-cp-1'
) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/credential-pools') {
      return { data: { success: true, data: getData() } }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'credential_pool.manage',
            methods: [{ method: '2fa', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    return { data: { success: true, data: { topics: [], nodes: [] } } }
  })

  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            proof_token: proofToken,
            method: '2fa',
            scope: 'credential_pool.manage',
            expires_at: Math.floor(Date.now() / 1000) + 60,
          },
        },
      }
    }
    if (url === '/api/credential-pools/action') {
      return { data: { success: true } }
    }
    return { data: { success: true } }
  })

  return { get, post }
}

async function completeTwoFactorStepUp() {
  await userEvent.type(
    await screen.findByLabelText('Authenticator code or backup code'),
    '123456'
  )
  await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('credential pool helpers and normalization', () => {
  it('normalizes null and missing collections without throwing', () => {
    const normalized = normalizeCredentialPoolsData({
      enabled: true,
      health_enforce: null,
      safe_retry: undefined,
      pools: [
        {
          id: 1,
          pool_key: 'null-safe',
          provider: null,
          region: undefined,
          scope: null,
          status: 'active',
          revision: 2,
          allowed_origins: null,
          allowed_models: undefined,
          channels: [
            {
              id: 5,
              name: null,
              models: null,
              routing_state: 'active',
              fixed_slot_id: 0,
            },
          ],
          slots: [
            {
              id: 9,
              slot_key: 's1',
              account_ref: null,
              label: null,
              weight: 50,
              state: 'active',
              active_version_id: 1,
              rotation_ready: false,
              versions: [
                {
                  id: 1,
                  version: 1,
                  state: 'active',
                  verified_at: null,
                  created_at: 0,
                  health: null,
                },
              ],
            },
          ],
        },
      ],
    })

    expect(normalized.enabled).toBe(true)
    expect(normalized.health_enforce).toBe(false)
    expect(normalized.pools[0].allowed_origins).toEqual([])
    expect(normalized.pools[0].allowed_models).toEqual([])
    expect(normalized.pools[0].channels[0].models).toEqual([])
    expect(normalized.pools[0].slots[0].versions[0].health).toEqual([])
  })

  it('enforces action rules and constructs exact 6-field action payloads', () => {
    const [pool] = createFixturePools()
    const activeSlot = pool.slots[0]
    const drainingSlot = pool.slots[1]

    expect(
      getSlotActionAvailability('rotate', activeSlot, true, tIdentity).allowed
    ).toBe(true)
    expect(
      getSlotActionAvailability('rotate', activeSlot, false, tIdentity)
    ).toEqual({
      allowed: false,
      reason: 'Credential pool management is disabled on this server.',
    })
    expect(
      getSlotActionAvailability('rotate', drainingSlot, true, tIdentity).allowed
    ).toBe(false)
    expect(
      getSlotActionAvailability('drain', activeSlot, true, tIdentity).allowed
    ).toBe(true)
    expect(
      getSlotActionAvailability('resume', drainingSlot, true, tIdentity).allowed
    ).toBe(true)

    const activeVersion = activeSlot.versions[0]
    const drainingVersion = activeSlot.versions[1]
    const retiredVersion = drainingSlot.versions[0]

    expect(
      getVersionActionAvailability('verify', activeVersion, true, tIdentity)
        .allowed
    ).toBe(true)
    expect(
      getVersionActionAvailability('verify', drainingVersion, true, tIdentity)
        .allowed
    ).toBe(true)
    expect(
      getVersionActionAvailability('verify', retiredVersion, true, tIdentity)
        .allowed
    ).toBe(false)
    expect(
      getVersionActionAvailability('retire', activeVersion, true, tIdentity)
        .allowed
    ).toBe(false)
    expect(
      getVersionActionAvailability('retire', drainingVersion, true, tIdentity)
        .allowed
    ).toBe(true)
    expect(
      getVersionActionAvailability('retire', retiredVersion, true, tIdentity)
        .allowed
    ).toBe(false)

    expect(buildSlotActionPayload('rotate', pool, activeSlot)).toEqual({
      action: 'rotate',
      pool_id: 10,
      slot_id: 21,
      version_id: 302,
      expected_revision: 7,
      weight: 0,
    })
    expect(buildSlotActionPayload('weight', pool, activeSlot, 85)).toEqual({
      action: 'weight',
      pool_id: 10,
      slot_id: 21,
      version_id: 302,
      expected_revision: 7,
      weight: 85,
    })
    expect(
      buildVersionActionPayload('retire', pool, activeSlot, drainingVersion)
    ).toEqual({
      action: 'retire',
      pool_id: 10,
      slot_id: 21,
      version_id: 301,
      expected_revision: 7,
      weight: 0,
    })

    expect(parseSlotWeight('1')).toBe(1)
    expect(parseSlotWeight('100')).toBe(100)
    expect(parseSlotWeight('0')).toBeNull()
    expect(parseSlotWeight('101')).toBeNull()
    expect(parseSlotWeight('12.5')).toBeNull()
  })
})

describe('CredentialPools page', () => {
  it('renders empty state with no hardcoded demo pools when backend returns []', async () => {
    mockPoolsAndVerification(() => createFixtureData({ pools: [] }))
    renderPage()

    expect(
      await screen.findByText('No credential pools configured')
    ).toBeInTheDocument()
  })

  it('renders error state and recovers on retry', async () => {
    let attempt = 0
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/credential-pools') {
        attempt += 1
        if (attempt === 1) {
          throw new Error('internal stack should not leak')
        }
        return { data: { success: true, data: createFixtureData() } }
      }
      return { data: { success: true, data: { topics: [], nodes: [] } } }
    })

    renderPage()
    expect(
      await screen.findByText('Failed to load credential pools')
    ).toBeInTheDocument()
    expect(
      screen.queryByText('internal stack should not leak')
    ).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('OpenAI Auto Channel')).toBeInTheDocument()
  })

  it('disables all writes and shows banner when feature is disabled', async () => {
    const { post } = mockPoolsAndVerification(() =>
      createFixtureData({ enabled: false })
    )
    renderPage()

    expect(
      await screen.findByText('Credential pools are disabled')
    ).toBeInTheDocument()
    const rotateBtn = screen.getByRole('button', {
      name: 'Rotate slot slot-01',
    })
    const drainBtn = screen.getByRole('button', { name: 'Drain slot slot-01' })
    const resumeBtn = screen.getByRole('button', {
      name: 'Resume slot slot-02',
    })

    expect(rotateBtn).toBeDisabled()
    expect(drainBtn).toBeDisabled()
    expect(resumeBtn).toBeDisabled()
    expect(post).not.toHaveBeenCalled()
  })

  it('filters pools, switches selected pool, and renders channels Auto vs Fixed binding', async () => {
    mockPoolsAndVerification(() => createFixtureData())
    renderPage()

    expect(await screen.findByText('OpenAI Auto Channel')).toBeInTheDocument()
    expect(screen.getByText('Auto')).toBeInTheDocument()
    expect(screen.getByText('Fixed: slot-01')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: /anthropic-eu/i }))
    expect(await screen.findByText('No slots in this pool')).toBeInTheDocument()
    expect(screen.getByText('No channels bound')).toBeInTheDocument()

    await userEvent.type(
      screen.getByLabelText('Search credential pools'),
      'gpt-4.1'
    )
    expect(await screen.findByText('OpenAI Auto Channel')).toBeInTheDocument()
    expect(screen.queryByText('anthropic-eu')).not.toBeInTheDocument()
  })

  it('requires confirm and single-use step-up proof matching exact POST body for rotation', async () => {
    let revision = 7
    const { post } = mockPoolsAndVerification(() => {
      const data = createFixtureData()
      data.pools[0].revision = revision
      return data
    }, 'rotate-proof-token')

    renderPage()
    const rotateBtn = await screen.findByRole('button', {
      name: 'Rotate slot slot-01',
    })
    await userEvent.click(rotateBtn)

    const confirmDialog = await screen.findByRole('alertdialog')
    expect(
      within(confirmDialog).getByText('Rotate slot credential')
    ).toBeInTheDocument()
    expect(within(confirmDialog).queryByRole('textbox')).not.toBeInTheDocument()

    revision = 8
    await userEvent.click(
      within(confirmDialog).getByRole('button', { name: 'Rotate credential' })
    )

    await screen.findByLabelText('Authenticator code or backup code')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(post).not.toHaveBeenCalledWith(
      '/api/credential-pools/action',
      expect.anything(),
      expect.anything()
    )

    await completeTwoFactorStepUp()

    const expectedBody = {
      action: 'rotate',
      pool_id: 10,
      slot_id: 21,
      version_id: 302,
      expected_revision: 7,
      weight: 0,
    }

    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/credential-pools/action',
        expectedBody,
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'rotate-proof-token' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'credential_pool.manage',
        context: expectedBody,
      }),
      expect.anything()
    )
  })

  it('validates weight 1-100 and submits exact payload with security proof', async () => {
    const { post } = mockPoolsAndVerification(
      () => createFixtureData(),
      'weight-proof-token'
    )
    renderPage()

    await userEvent.click(
      await screen.findByRole('button', {
        name: 'Edit weight for slot slot-01',
      })
    )
    const input = await screen.findByLabelText('Weight (1-100)')
    await userEvent.clear(input)
    await userEvent.type(input, '150')
    expect(
      screen.getByText('Weight must be a whole number between 1 and 100.')
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save weight' })).toBeDisabled()

    await userEvent.clear(input)
    await userEvent.type(input, '80')
    await userEvent.click(screen.getByRole('button', { name: 'Save weight' }))
    await completeTwoFactorStepUp()

    const expectedBody = {
      action: 'weight',
      pool_id: 10,
      slot_id: 21,
      version_id: 302,
      expected_revision: 7,
      weight: 80,
    }

    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/credential-pools/action',
        expectedBody,
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'weight-proof-token' },
          singleUseAuthorization: true,
        })
      )
    )
  })

  it('targets version.id on retire, blocks pinned-channel drain, and refreshes on POOL_CONFLICT', async () => {
    let revision = 7
    let loadCount = 0
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/credential-pools') {
        loadCount += 1
        const data = createFixtureData()
        data.pools[0].revision = revision
        return { data: { success: true, data } }
      }
      if (url === '/api/verify/methods') {
        return {
          data: {
            success: true,
            data: {
              scope: 'credential_pool.manage',
              methods: [{ method: '2fa', available: true }],
              oauth_providers: [],
              password_encryption_enabled: false,
            },
          },
        }
      }
      return { data: { success: true, data: { topics: [], nodes: [] } } }
    })

    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        return {
          data: {
            success: true,
            data: {
              proof_token: 'retire-proof-token',
              method: '2fa',
              scope: 'credential_pool.manage',
              expires_at: Math.floor(Date.now() / 1000) + 60,
            },
          },
        }
      }
      revision = 9
      return {
        data: {
          success: false,
          code: 'POOL_CONFLICT',
          message: 'Pool revision changed',
        },
      }
    })

    renderPage()

    expect(
      await screen.findByRole('button', { name: 'Drain slot slot-01' })
    ).toBeDisabled()

    // Expand versions and retire the draining v1 (id 301)
    await userEvent.click(
      screen.getByRole('button', { name: 'Toggle versions for slot slot-01' })
    )
    expect(
      screen.getByRole('button', { name: 'Retire version v2' })
    ).toBeDisabled()
    await userEvent.click(
      screen.getByRole('button', { name: 'Retire version v1' })
    )
    await userEvent.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Retire version',
      })
    )
    await completeTwoFactorStepUp()

    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/credential-pools/action',
        {
          action: 'retire',
          pool_id: 10,
          slot_id: 21,
          version_id: 301,
          expected_revision: 7,
          weight: 0,
        },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'retire-proof-token' },
          singleUseAuthorization: true,
        })
      )
    )

    // POOL_CONFLICT refreshes the query so rev 9 is displayed instead of stale rev 7
    await waitFor(() => expect(loadCount).toBeGreaterThanOrEqual(2))
    expect(get).toHaveBeenCalledWith('/api/credential-pools')
    expect(await screen.findAllByText('rev 9')).not.toHaveLength(0)
  })
})
