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
import type { TFunction } from 'i18next'

import type {
  CredentialPool,
  CredentialPoolAction,
  CredentialPoolActionPayload,
  CredentialPoolHealth,
  CredentialPoolSlot,
  CredentialPoolVersion,
} from '../types'

export type HealthSeverity = 'healthy' | 'warning' | 'danger' | 'neutral'

export interface SlotHealthSummary {
  severity: HealthSeverity
  state: string
  reason: string
  untilAt: number
  alertCount: number
  entries: CredentialPoolHealth[]
}

export interface ActionAvailability {
  allowed: boolean
  reason?: string
}

export interface PoolOverviewMetrics {
  totalSlots: number
  activeSlots: number
  drainingSlots: number
  rotationReadySlots: number
  healthAlertSlots: number
  channelCount: number
}

export interface GlobalPoolStats {
  totalPools: number
  activePools: number
  totalSlots: number
  activeSlots: number
  rotationReadySlots: number
  healthAlertSlots: number
  boundChannels: number
}

export const WEIGHT_MIN = 1
export const WEIGHT_MAX = 100

export function getSortedVersions(
  versions: CredentialPoolVersion[]
): CredentialPoolVersion[] {
  return [...versions].sort((a, b) => {
    if (b.version !== a.version) return b.version - a.version
    return b.id - a.id
  })
}

export function getActiveVersion(
  slot: CredentialPoolSlot
): CredentialPoolVersion | undefined {
  if (slot.active_version_id > 0) {
    const matched = slot.versions.find(
      (version) => version.id === slot.active_version_id
    )
    if (matched) return matched
  }
  return undefined
}

export function classifyHealthState(state: string): HealthSeverity {
  const normalized = state.trim().toLowerCase()
  if (!normalized || normalized === 'healthy' || normalized === 'ok') {
    return 'healthy'
  }
  if (normalized === 'suspended' || normalized === 'revoked') {
    return 'danger'
  }
  if (normalized === 'cooldown') return 'warning'
  return 'neutral'
}

const SEVERITY_RANK: Record<HealthSeverity, number> = {
  healthy: 0,
  neutral: 1,
  warning: 2,
  danger: 3,
}

export function summarizeVersionHealth(
  healthEntries: CredentialPoolHealth[]
): SlotHealthSummary {
  if (healthEntries.length === 0) {
    return {
      severity: 'healthy',
      state: 'healthy',
      reason: '',
      untilAt: 0,
      alertCount: 0,
      entries: [],
    }
  }

  let primary = healthEntries[0]
  let maxSeverity = classifyHealthState(primary.state)
  let alertCount = 0

  for (const entry of healthEntries) {
    const severity = classifyHealthState(entry.state)
    if (severity !== 'healthy') {
      alertCount += 1
    }
    if (
      SEVERITY_RANK[severity] > SEVERITY_RANK[maxSeverity] ||
      (SEVERITY_RANK[severity] === SEVERITY_RANK[maxSeverity] &&
        entry.until_at > primary.until_at)
    ) {
      primary = entry
      maxSeverity = severity
    }
  }

  return {
    severity: maxSeverity,
    state: primary.state || 'healthy',
    reason: primary.reason,
    untilAt: primary.until_at,
    alertCount,
    entries: healthEntries,
  }
}

export function summarizeSlotHealth(
  slot: CredentialPoolSlot
): SlotHealthSummary {
  const activeVersion = getActiveVersion(slot)
  if (!activeVersion) {
    return {
      ...summarizeVersionHealth([]),
      severity: 'neutral',
      state: 'unknown',
    }
  }
  return summarizeVersionHealth(activeVersion.health)
}

export function getPoolMetrics(pool: CredentialPool): PoolOverviewMetrics {
  let activeSlots = 0
  let drainingSlots = 0
  let rotationReadySlots = 0
  let healthAlertSlots = 0

  for (const slot of pool.slots) {
    if (slot.state === 'active') {
      activeSlots += 1
      if (slot.rotation_ready) {
        rotationReadySlots += 1
      }
    } else if (slot.state === 'draining') {
      drainingSlots += 1
    }
    if (summarizeSlotHealth(slot).alertCount > 0) {
      healthAlertSlots += 1
    }
  }

  return {
    totalSlots: pool.slots.length,
    activeSlots,
    drainingSlots,
    rotationReadySlots,
    healthAlertSlots,
    channelCount: pool.channels.length,
  }
}

export function getGlobalPoolStats(pools: CredentialPool[]): GlobalPoolStats {
  const stats: GlobalPoolStats = {
    totalPools: pools.length,
    activePools: 0,
    totalSlots: 0,
    activeSlots: 0,
    rotationReadySlots: 0,
    healthAlertSlots: 0,
    boundChannels: 0,
  }

  for (const pool of pools) {
    if (pool.status === 'active') {
      stats.activePools += 1
    }
    const metrics = getPoolMetrics(pool)
    stats.totalSlots += metrics.totalSlots
    stats.activeSlots += metrics.activeSlots
    stats.rotationReadySlots += metrics.rotationReadySlots
    stats.healthAlertSlots += metrics.healthAlertSlots
    stats.boundChannels += metrics.channelCount
  }

  return stats
}

export function getSlotActionAvailability(
  action: Extract<
    CredentialPoolAction,
    'rotate' | 'drain' | 'resume' | 'weight'
  >,
  slot: CredentialPoolSlot,
  featureEnabled: boolean,
  t: TFunction
): ActionAvailability {
  if (!featureEnabled) {
    return {
      allowed: false,
      reason: t('Credential pool management is disabled on this server.'),
    }
  }

  switch (action) {
    case 'rotate':
      if (slot.state !== 'active') {
        return {
          allowed: false,
          reason: t('Only active slots can be rotated.'),
        }
      }
      if (!slot.rotation_ready) {
        return {
          allowed: false,
          reason: t('No staged rotation secret is ready on the server.'),
        }
      }
      return { allowed: true }
    case 'drain':
      if (slot.state !== 'active') {
        return {
          allowed: false,
          reason: t('Only active slots can be drained.'),
        }
      }
      return { allowed: true }
    case 'resume':
      if (slot.state !== 'draining') {
        return {
          allowed: false,
          reason: t('Only draining slots can be resumed.'),
        }
      }
      return { allowed: true }
    case 'weight':
      return {
        allowed:
          slot.active_version_id > 0 &&
          (slot.state === 'active' || slot.state === 'draining'),
      }
  }
}

export function getVersionActionAvailability(
  action: Extract<CredentialPoolAction, 'verify' | 'retire'>,
  version: CredentialPoolVersion,
  featureEnabled: boolean,
  t: TFunction
): ActionAvailability {
  if (!featureEnabled) {
    return {
      allowed: false,
      reason: t('Credential pool management is disabled on this server.'),
    }
  }

  switch (action) {
    case 'verify':
      if (version.state !== 'active' && version.state !== 'draining') {
        return {
          allowed: false,
          reason: t('Only active or draining versions can be verified.'),
        }
      }
      return { allowed: true }
    case 'retire':
      if (version.state !== 'draining') {
        return {
          allowed: false,
          reason: t('Only draining versions can be retired.'),
        }
      }
      return { allowed: true }
  }
}

export function buildSlotActionPayload(
  action: Extract<
    CredentialPoolAction,
    'rotate' | 'drain' | 'resume' | 'weight'
  >,
  pool: CredentialPool,
  slot: CredentialPoolSlot,
  weight?: number
): CredentialPoolActionPayload {
  return {
    action,
    pool_id: pool.id,
    slot_id: slot.id,
    version_id: slot.active_version_id,
    expected_revision: pool.revision,
    weight: action === 'weight' ? (weight ?? slot.weight) : 0,
  }
}

export function buildVersionActionPayload(
  action: Extract<CredentialPoolAction, 'verify' | 'retire'>,
  pool: CredentialPool,
  slot: CredentialPoolSlot,
  version: CredentialPoolVersion
): CredentialPoolActionPayload {
  return {
    action,
    pool_id: pool.id,
    slot_id: slot.id,
    version_id: version.id,
    expected_revision: pool.revision,
    weight: 0,
  }
}

export function parseSlotWeight(value: string): number | null {
  const trimmed = value.trim()
  if (!/^\d+$/.test(trimmed)) return null
  const parsed = Number.parseInt(trimmed, 10)
  if (!Number.isInteger(parsed) || parsed < WEIGHT_MIN || parsed > WEIGHT_MAX) {
    return null
  }
  return parsed
}

export function matchesPoolFilters(
  pool: CredentialPool,
  searchQuery: string,
  statusFilter: string,
  providerFilter: string
): boolean {
  if (statusFilter !== 'all' && pool.status !== statusFilter) {
    return false
  }
  if (providerFilter !== 'all' && pool.provider !== providerFilter) {
    return false
  }

  const query = searchQuery.trim().toLowerCase()
  if (!query) return true

  const topFields = [pool.pool_key, pool.provider, pool.region, pool.scope]
  if (topFields.some((field) => field.toLowerCase().includes(query))) {
    return true
  }
  if (
    pool.allowed_models.some((model) => model.toLowerCase().includes(query))
  ) {
    return true
  }
  if (
    pool.allowed_origins.some((origin) => origin.toLowerCase().includes(query))
  ) {
    return true
  }
  if (
    pool.slots.some(
      (slot) =>
        slot.slot_key.toLowerCase().includes(query) ||
        slot.label.toLowerCase().includes(query) ||
        slot.account_ref.toLowerCase().includes(query)
    )
  ) {
    return true
  }
  if (
    pool.channels.some(
      (channel) =>
        channel.name.toLowerCase().includes(query) ||
        String(channel.id).includes(query) ||
        channel.models.some((model) => model.toLowerCase().includes(query))
    )
  ) {
    return true
  }

  return false
}
