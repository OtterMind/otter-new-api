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
import { AlertTriangle, KeyRound, Radio, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ProviderBadge } from '@/components/provider-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { getPoolMetrics } from '../lib/pool-helpers'
import type { CredentialPool } from '../types'
import { PoolStatusBadge } from './status-badges'

interface PoolOverviewListProps {
  pools: CredentialPool[]
  totalPoolCount: number
  selectedPoolId: number | null
  onSelectPool: (poolId: number) => void
  hasActiveFilters: boolean
  onClearFilters: () => void
}

export function PoolOverviewList(props: PoolOverviewListProps) {
  const { t, i18n } = useTranslation()
  const intlLocale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  return (
    <Card size='sm' className='gap-3'>
      <CardHeader className='border-b pb-3'>
        <div className='flex items-center justify-between gap-2'>
          <CardTitle>{t('Pools')}</CardTitle>
          <span className='text-muted-foreground text-xs tabular-nums'>
            {props.hasActiveFilters
              ? t('{{shown}} of {{total}}', {
                  shown: formatNumber(props.pools.length, intlLocale),
                  total: formatNumber(props.totalPoolCount, intlLocale),
                })
              : formatNumber(props.pools.length, intlLocale)}
          </span>
        </div>
      </CardHeader>
      <CardContent className='px-2 pb-1'>
        {props.pools.length === 0 ? (
          <EmptyState
            icon={KeyRound}
            className='min-h-[200px]'
            title={t('No matching pools')}
            description={t('Try adjusting the search or filter criteria.')}
            action={
              props.hasActiveFilters ? (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={props.onClearFilters}
                >
                  {t('Clear filters')}
                </Button>
              ) : undefined
            }
          />
        ) : (
          <ul
            className='max-h-[360px] space-y-1.5 overflow-y-auto p-1 lg:max-h-[calc(100vh-20rem)]'
            aria-label={t('Credential pool list')}
          >
            {props.pools.map((pool) => {
              const metrics = getPoolMetrics(pool)
              const isSelected = pool.id === props.selectedPoolId
              return (
                <li key={pool.id}>
                  <button
                    type='button'
                    onClick={() => props.onSelectPool(pool.id)}
                    aria-pressed={isSelected}
                    className={cn(
                      'focus-visible:ring-ring w-full rounded-lg border p-3 text-left transition-colors outline-none focus-visible:ring-2',
                      isSelected
                        ? 'border-primary bg-primary/5 ring-primary/20 ring-1'
                        : 'border-border/70 bg-background hover:bg-muted/50'
                    )}
                  >
                    <div className='flex items-start justify-between gap-2'>
                      <span
                        className='min-w-0 truncate font-mono text-sm font-semibold'
                        title={pool.pool_key}
                      >
                        {pool.pool_key || `#${pool.id}`}
                      </span>
                      <PoolStatusBadge
                        status={pool.status}
                        className='shrink-0'
                      />
                    </div>

                    <div className='mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'>
                      {pool.provider ? (
                        <ProviderBadge
                          iconKey={pool.provider}
                          label={pool.provider}
                          className='max-w-[140px]'
                        />
                      ) : null}
                      {pool.region ? (
                        <span
                          className='text-muted-foreground max-w-[110px] truncate'
                          title={pool.region}
                        >
                          {pool.region}
                        </span>
                      ) : null}
                      {pool.scope ? (
                        <span
                          className='text-muted-foreground max-w-[110px] truncate'
                          title={pool.scope}
                        >
                          {pool.scope}
                        </span>
                      ) : null}
                      <span className='text-muted-foreground ml-auto font-mono text-[11px] tabular-nums'>
                        {t('rev {{revision}}', { revision: pool.revision })}
                      </span>
                    </div>

                    <div className='mt-2.5 flex flex-wrap items-center gap-1.5'>
                      <Badge variant='secondary' className='tabular-nums'>
                        {t('{{active}}/{{total}} slots', {
                          active: formatNumber(metrics.activeSlots, intlLocale),
                          total: formatNumber(metrics.totalSlots, intlLocale),
                        })}
                      </Badge>
                      <Badge variant='outline' className='tabular-nums'>
                        <Radio className='size-3' aria-hidden='true' />
                        {t('{{count}} channels', {
                          count: metrics.channelCount,
                        })}
                      </Badge>
                      {metrics.rotationReadySlots > 0 ? (
                        <Badge
                          variant='outline'
                          className='border-emerald-500/40 bg-emerald-500/10 text-emerald-700 tabular-nums dark:text-emerald-300'
                        >
                          <RefreshCw className='size-3' aria-hidden='true' />
                          {t('{{count}} ready', {
                            count: metrics.rotationReadySlots,
                          })}
                        </Badge>
                      ) : null}
                      {metrics.healthAlertSlots > 0 ? (
                        <Badge variant='warning' className='tabular-nums'>
                          <AlertTriangle
                            className='size-3'
                            aria-hidden='true'
                          />
                          {t('{{count}} alerts', {
                            count: metrics.healthAlertSlots,
                          })}
                        </Badge>
                      ) : null}
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}
