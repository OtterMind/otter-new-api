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
import i18next from 'i18next'

import { api } from '@/lib/api'
import {
  getServerErrorMessageKey,
  getServerErrorSources,
  safeServerErrorMessage,
} from '@/lib/server-error-message'

import type {
  CredentialPool,
  CredentialPoolActionErrorCode,
  CredentialPoolActionPayload,
  CredentialPoolChannel,
  CredentialPoolHealth,
  CredentialPoolSlot,
  CredentialPoolVersion,
  CredentialPoolsData,
} from './types'

export const CREDENTIAL_POOLS_QUERY_KEY = ['credential-pools'] as const

interface CredentialPoolsApiResponse {
  success: boolean
  data?: Partial<CredentialPoolsData> | null
  code?: string
  message?: string
  message_key?: string
  message_params?: Record<string, unknown>
}

interface CredentialPoolActionApiResponse {
  success: boolean
  code?: string
  message?: string
  message_key?: string
  message_params?: Record<string, unknown>
}

export class CredentialPoolApiError extends Error {
  readonly code?: string
  readonly [safeServerErrorMessage] = true

  constructor(message: string, code?: string) {
    super(message)
    this.name = 'CredentialPoolApiError'
    this.code = code
  }
}

function asString(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback
}

function asBoolean(value: unknown): boolean {
  return value === true
}

function asStringArray(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  return value.filter((item): item is string => typeof item === 'string')
}

function normalizeHealth(value: unknown): CredentialPoolHealth {
  const raw =
    value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  return {
    scope_type: asString(raw.scope_type),
    state: asString(raw.state),
    reason: asString(raw.reason),
    until_at: asNumber(raw.until_at, 0),
  }
}

function normalizeVersion(value: unknown): CredentialPoolVersion {
  const raw =
    value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  return {
    id: asNumber(raw.id, 0),
    version: asNumber(raw.version, 0),
    state: asString(raw.state),
    verified_at: asNumber(raw.verified_at, 0),
    created_at: asNumber(raw.created_at, 0),
    health: Array.isArray(raw.health) ? raw.health.map(normalizeHealth) : [],
  }
}

function normalizeSlot(value: unknown): CredentialPoolSlot {
  const raw =
    value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  return {
    id: asNumber(raw.id, 0),
    slot_key: asString(raw.slot_key),
    account_ref: asString(raw.account_ref),
    label: asString(raw.label),
    weight: asNumber(raw.weight, 0),
    state: asString(raw.state),
    active_version_id: asNumber(raw.active_version_id, 0),
    rotation_ready: asBoolean(raw.rotation_ready),
    versions: Array.isArray(raw.versions)
      ? raw.versions.map(normalizeVersion)
      : [],
  }
}

function normalizeChannel(value: unknown): CredentialPoolChannel {
  const raw =
    value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  return {
    id: asNumber(raw.id, 0),
    name: asString(raw.name),
    models: asStringArray(raw.models),
    routing_state: asString(raw.routing_state),
    fixed_slot_id: asNumber(raw.fixed_slot_id, 0),
  }
}

function normalizePool(value: unknown): CredentialPool {
  const raw =
    value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  return {
    id: asNumber(raw.id, 0),
    pool_key: asString(raw.pool_key),
    provider: asString(raw.provider),
    region: asString(raw.region),
    scope: asString(raw.scope),
    status: asString(raw.status),
    revision: asNumber(raw.revision, 0),
    allowed_origins: asStringArray(raw.allowed_origins),
    allowed_models: asStringArray(raw.allowed_models),
    channels: Array.isArray(raw.channels)
      ? raw.channels.map(normalizeChannel)
      : [],
    slots: Array.isArray(raw.slots) ? raw.slots.map(normalizeSlot) : [],
  }
}

export function normalizeCredentialPoolsData(
  value: unknown
): CredentialPoolsData {
  const raw =
    value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  return {
    enabled: asBoolean(raw.enabled),
    health_enforce: asBoolean(raw.health_enforce),
    safe_retry: asBoolean(raw.safe_retry),
    pools: Array.isArray(raw.pools) ? raw.pools.map(normalizePool) : [],
  }
}

function getPoolErrorCodeFallbackMessage(code?: string): string {
  switch (code as CredentialPoolActionErrorCode | undefined) {
    case 'POOL_CONFLICT':
      return i18next.t(
        'Pool state changed before this action completed. Data has been refreshed; review the latest state and try again.'
      )
    case 'POOL_BLOCKED':
      return i18next.t(
        'This action is blocked by active dependencies or runtime policy.'
      )
    case 'POOL_UNAVAILABLE':
      return i18next.t(
        'Required staged credential material or pool management is currently unavailable.'
      )
    case 'POOL_INVALID':
      return i18next.t(
        'This action is not valid for the current credential pool state.'
      )
    default:
      return i18next.t('Failed to complete credential pool action.')
  }
}

export function extractCredentialPoolErrorCode(
  error: unknown
): string | undefined {
  if (error instanceof CredentialPoolApiError && error.code) {
    return error.code
  }
  for (const source of getServerErrorSources(error)) {
    if (typeof source.code === 'string' && source.code.startsWith('POOL_')) {
      return source.code
    }
  }
  return undefined
}

function toSafeCredentialPoolError(
  error: unknown,
  fallbackMessage?: string
): CredentialPoolApiError {
  if (error instanceof CredentialPoolApiError) {
    return error
  }

  const code = extractCredentialPoolErrorCode(error)
  if (code) {
    return new CredentialPoolApiError(
      getPoolErrorCodeFallbackMessage(code),
      code
    )
  }
  const knownMessageKey = getServerErrorMessageKey(error)
  if (knownMessageKey && i18next.exists(knownMessageKey)) {
    return new CredentialPoolApiError(i18next.t(knownMessageKey), code)
  }
  return new CredentialPoolApiError(
    fallbackMessage ?? i18next.t('Failed to complete credential pool action.')
  )
}

export async function getCredentialPools(): Promise<CredentialPoolsData> {
  try {
    const response = await api.get<CredentialPoolsApiResponse>(
      '/api/credential-pools'
    )
    const body = response.data
    if (!body || body.success !== true) {
      throw toSafeCredentialPoolError(
        body,
        i18next.t('Failed to load credential pools.')
      )
    }
    return normalizeCredentialPoolsData(body.data)
  } catch (error) {
    throw toSafeCredentialPoolError(
      error,
      i18next.t('Failed to load credential pools.')
    )
  }
}

export async function executeCredentialPoolAction(
  payload: CredentialPoolActionPayload,
  proofToken: string
): Promise<void> {
  // Send the exact contract shape so the body matches the verified proof context.
  const requestBody: CredentialPoolActionPayload = {
    action: payload.action,
    pool_id: payload.pool_id,
    slot_id: payload.slot_id,
    version_id: payload.version_id,
    expected_revision: payload.expected_revision,
    weight: payload.weight,
  }

  try {
    const response = await api.post<CredentialPoolActionApiResponse>(
      '/api/credential-pools/action',
      requestBody,
      {
        headers: {
          'X-Security-Proof': proofToken,
        },
        singleUseAuthorization: true,
        skipBusinessError: true,
      }
    )
    const body = response.data
    if (!body || body.success !== true) {
      throw toSafeCredentialPoolError(body)
    }
  } catch (error) {
    throw toSafeCredentialPoolError(error)
  }
}
