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
import { CheckCircle2, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { formatTimestampToDate } from '@/lib/format'

import {
  getSortedVersions,
  getVersionActionAvailability,
  summarizeVersionHealth,
} from '../lib/pool-helpers'
import type { CredentialPoolSlot, CredentialPoolVersion } from '../types'
import { ActionButtonWithReason } from './action-button'
import { HealthSummaryBadge, VersionStateBadge } from './status-badges'

interface VersionHistoryPanelProps {
  slot: CredentialPoolSlot
  featureEnabled: boolean
  isActionPending: boolean
  onRequestVersionAction: (
    action: 'verify' | 'retire',
    slot: CredentialPoolSlot,
    version: CredentialPoolVersion
  ) => void
}

export function VersionHistoryPanel(props: VersionHistoryPanelProps) {
  const { t } = useTranslation()
  const versions = getSortedVersions(props.slot.versions)

  if (versions.length === 0) {
    return (
      <div className='text-muted-foreground rounded-md border border-dashed px-3 py-4 text-center text-xs'>
        {t('No credential versions recorded for this slot.')}
      </div>
    )
  }

  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h4 className='text-muted-foreground text-xs font-medium tracking-wide uppercase'>
          {t('Version history')}
        </h4>
        <span className='text-muted-foreground text-xs'>
          {t(
            'Verification checks local key material. Only draining versions with no dependencies can be retired.'
          )}
        </span>
      </div>
      <div className='divide-y rounded-lg border'>
        {versions.map((version) => {
          const isCurrent = version.id === props.slot.active_version_id
          const healthSummary = summarizeVersionHealth(version.health)
          const verifyAvailability = getVersionActionAvailability(
            'verify',
            version,
            props.featureEnabled,
            t
          )
          const retireAvailability = getVersionActionAvailability(
            'retire',
            version,
            props.featureEnabled,
            t
          )

          return (
            <div
              key={version.id}
              className='bg-background/80 flex flex-col gap-2 px-3 py-2.5 sm:flex-row sm:items-center sm:justify-between'
            >
              <div className='min-w-0 space-y-1'>
                <div className='flex flex-wrap items-center gap-2'>
                  <span className='font-mono text-xs font-semibold'>
                    {`v${version.version}`}
                  </span>
                  {isCurrent ? (
                    <Badge
                      variant='secondary'
                      className='h-4 px-1.5 text-[11px]'
                    >
                      {t('Current')}
                    </Badge>
                  ) : null}
                  <VersionStateBadge state={version.state} />
                  <HealthSummaryBadge summary={healthSummary} />
                </div>
                <div className='text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs tabular-nums'>
                  <span>
                    {t('Created: {{time}}', {
                      time: formatTimestampToDate(
                        version.created_at,
                        'seconds'
                      ),
                    })}
                  </span>
                  <span>
                    {version.verified_at > 0
                      ? t('Verified: {{time}}', {
                          time: formatTimestampToDate(
                            version.verified_at,
                            'seconds'
                          ),
                        })
                      : t('Not verified')}
                  </span>
                  {healthSummary.reason ? (
                    <span
                      className='text-foreground/80 max-w-sm truncate'
                      title={healthSummary.reason}
                    >
                      {healthSummary.reason}
                    </span>
                  ) : null}
                </div>
              </div>

              <div className='flex shrink-0 flex-wrap items-center gap-1.5'>
                <ActionButtonWithReason
                  availability={verifyAvailability}
                  busy={props.isActionPending}
                  variant='outline'
                  size='xs'
                  ariaLabel={t('Verify version v{{version}}', {
                    version: version.version,
                  })}
                  onClick={() =>
                    props.onRequestVersionAction('verify', props.slot, version)
                  }
                >
                  <CheckCircle2 className='size-3.5' aria-hidden='true' />
                  {t('Verify')}
                </ActionButtonWithReason>
                <ActionButtonWithReason
                  availability={retireAvailability}
                  busy={props.isActionPending}
                  variant='destructive'
                  size='xs'
                  ariaLabel={t('Retire version v{{version}}', {
                    version: version.version,
                  })}
                  onClick={() =>
                    props.onRequestVersionAction('retire', props.slot, version)
                  }
                >
                  <Trash2 className='size-3.5' aria-hidden='true' />
                  {t('Retire')}
                </ActionButtonWithReason>
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
