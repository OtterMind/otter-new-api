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
import { useTranslation } from 'react-i18next'

import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Badge } from '@/components/ui/badge'
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampRelative, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  classifyHealthState,
  type HealthSeverity,
  type SlotHealthSummary,
} from '../lib/pool-helpers'

function translateLifecycleState(state: string, t: TFunction): string {
  switch (state.trim().toLowerCase()) {
    case 'active':
      return t('Active')
    case 'draining':
      return t('Draining')
    case 'disabled':
      return t('Disabled')
    case 'retired':
      return t('Retired')
    case 'revoked':
      return t('Revoked')
    case 'verified':
      return t('Verified')
    case 'pending_verify':
      return t('Pending verification')
    case 'legacy_readonly':
      return t('Legacy read-only')
    default:
      return state || t('Unknown')
  }
}

function getLifecycleVariant(state: string): StatusVariant {
  switch (state.trim().toLowerCase()) {
    case 'active':
      return 'success'
    case 'draining':
      return 'warning'
    case 'revoked':
      return 'danger'
    case 'verified':
    case 'pending_verify':
    case 'legacy_readonly':
      return 'info'
    case 'disabled':
    case 'retired':
      return 'neutral'
    default:
      return 'neutral'
  }
}

function translateHealthState(state: string, t: TFunction): string {
  switch (state.trim().toLowerCase()) {
    case '':
    case 'healthy':
    case 'ok':
      return t('Healthy')
    case 'cooldown':
      return t('Cooldown')
    case 'unknown':
      return t('Unknown')
    case 'suspended':
      return t('Suspended')
    case 'revoked':
      return t('Revoked')
    default:
      return state || t('Unknown')
  }
}

function translateHealthReason(reason: string, t: TFunction): string {
  switch (reason) {
    case 'auth_invalid':
      return t('Invalid credentials')
    case 'model_forbidden':
      return t('Model access denied')
    case 'rate_limited':
      return t('Rate limited')
    case 'insufficient_balance':
      return t('Insufficient balance')
    case 'upstream_unavailable':
      return t('Upstream unavailable')
    case 'manual_disable':
      return t('Manually disabled')
    case 'emergency_revoke':
      return t('Emergency revocation')
    default:
      return t('Unknown')
  }
}

function getSeverityVariant(severity: HealthSeverity): StatusVariant {
  switch (severity) {
    case 'healthy':
      return 'success'
    case 'warning':
      return 'warning'
    case 'danger':
      return 'danger'
    case 'neutral':
      return 'neutral'
  }
}

function translateScopeType(scopeType: string, t: TFunction): string {
  switch (scopeType.trim().toLowerCase()) {
    case 'global':
    case 'pool':
      return t('Pool')
    case 'slot':
      return t('Slot')
    case 'version':
      return t('Version')
    case 'account':
      return t('Account')
    case 'account_model':
      return t('Account and model')
    case 'version_model':
      return t('Version and model')
    case 'origin':
      return t('Origin')
    case 'provider':
      return t('Provider')
    case 'model':
      return t('Model')
    default:
      return scopeType || t('Scope')
  }
}

export function PoolStatusBadge(props: { status: string; className?: string }) {
  const { t } = useTranslation()
  return (
    <StatusBadge
      type='badge'
      showDot
      size='sm'
      variant={getLifecycleVariant(props.status)}
      label={translateLifecycleState(props.status, t)}
      className={props.className}
    />
  )
}

export function SlotStateBadge(props: { state: string; className?: string }) {
  const { t } = useTranslation()
  return (
    <StatusBadge
      type='badge'
      showDot
      size='sm'
      variant={getLifecycleVariant(props.state)}
      label={translateLifecycleState(props.state, t)}
      className={props.className}
    />
  )
}

export function VersionStateBadge(props: {
  state: string
  className?: string
}) {
  const { t } = useTranslation()
  return (
    <StatusBadge
      type='badge'
      showDot
      size='sm'
      variant={getLifecycleVariant(props.state)}
      label={translateLifecycleState(props.state, t)}
      className={props.className}
    />
  )
}

export function ChannelRoutingStateBadge(props: {
  state: string
  className?: string
}) {
  const { t } = useTranslation()
  return (
    <StatusBadge
      type='badge'
      showDot
      size='sm'
      variant={getLifecycleVariant(props.state)}
      label={translateLifecycleState(props.state, t)}
      className={props.className}
    />
  )
}

export function HealthSummaryBadge(props: {
  summary: SlotHealthSummary
  className?: string
}) {
  const { t, i18n } = useTranslation()
  const intlLocale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const variant = getSeverityVariant(props.summary.severity)
  const label = translateHealthState(props.summary.state, t)
  const hasDetails = props.summary.entries.length > 0

  if (!hasDetails) {
    return (
      <StatusBadge
        type='badge'
        showDot
        size='sm'
        variant={variant}
        label={label}
        className={props.className}
      />
    )
  }

  return (
    <Popover>
      <PopoverTrigger
        render={
          <button
            type='button'
            className={cn(
              'focus-visible:ring-ring inline-flex max-w-full items-center gap-1 rounded-4xl text-left outline-none focus-visible:ring-2',
              props.className
            )}
            aria-label={t('Inspect health details')}
          />
        }
      >
        <StatusBadge
          type='badge'
          showDot
          size='sm'
          variant={variant}
          label={
            props.summary.alertCount > 1
              ? `${label} (${props.summary.alertCount})`
              : label
          }
          className='cursor-pointer underline decoration-current/30 decoration-dotted underline-offset-2'
        />
      </PopoverTrigger>
      <PopoverContent align='start' className='w-80'>
        <PopoverHeader>
          <PopoverTitle>{t('Health details')}</PopoverTitle>
          <PopoverDescription>
            {t('Runtime health signals observed for this credential version.')}
          </PopoverDescription>
        </PopoverHeader>
        <ul className='mt-2 space-y-2'>
          {props.summary.entries.map((entry, index) => {
            const entryKey = `${index}:${entry.scope_type}:${entry.state}:${entry.reason}:${entry.until_at}`
            const entryVariant = getSeverityVariant(
              classifyHealthState(entry.state)
            )
            return (
              <li
                key={entryKey}
                className='bg-muted/40 space-y-1 rounded-md border p-2 text-xs'
              >
                <div className='flex items-center justify-between gap-2'>
                  <Badge variant='outline' className='font-normal'>
                    {translateScopeType(entry.scope_type, t)}
                  </Badge>
                  <StatusBadge
                    type='badge'
                    showDot
                    size='sm'
                    variant={entryVariant}
                    label={translateHealthState(entry.state, t)}
                  />
                </div>
                {entry.reason ? (
                  <p className='text-foreground break-words'>
                    {translateHealthReason(entry.reason, t)}
                  </p>
                ) : null}
                {entry.until_at > 0 ? (
                  <p className='text-muted-foreground tabular-nums'>
                    {t('Until {{relative}} ({{date}})', {
                      relative: formatTimestampRelative(
                        entry.until_at,
                        'seconds',
                        intlLocale
                      ),
                      date: formatTimestampToDate(entry.until_at, 'seconds'),
                    })}
                  </p>
                ) : null}
              </li>
            )
          })}
        </ul>
      </PopoverContent>
    </Popover>
  )
}
