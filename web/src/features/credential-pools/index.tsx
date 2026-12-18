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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  KeyRound,
  RefreshCw,
  Search,
  ShieldAlert,
  X,
} from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { TooltipProvider } from '@/components/ui/tooltip'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { NodeSyncIndicator } from '@/features/system-info/components/node-sync-indicator'
import { NODE_SYNC_QUERY_KEY } from '@/features/system-info/lib/node-sync'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  CREDENTIAL_POOLS_QUERY_KEY,
  executeCredentialPoolAction,
  extractCredentialPoolErrorCode,
  getCredentialPools,
} from './api'
import {
  ActionConfirmDialog,
  EditWeightDialog,
  type PendingConfirmAction,
  type WeightEditTarget,
} from './components/action-dialogs'
import { PoolDetailPanel } from './components/pool-detail-panel'
import { PoolOverviewList } from './components/pool-overview-list'
import {
  buildSlotActionPayload,
  buildVersionActionPayload,
  getGlobalPoolStats,
  matchesPoolFilters,
} from './lib/pool-helpers'
import type {
  CredentialPoolAction,
  CredentialPoolActionPayload,
  CredentialPoolSlot,
  CredentialPoolVersion,
} from './types'

const SYNC_TOPICS = ['credential_pools']

function StatCard(props: {
  label: string
  value: string
  sublabel?: string
  tone?: 'default' | 'success' | 'warning'
}) {
  let valueClassName = 'text-foreground'
  if (props.tone === 'success') {
    valueClassName = 'text-emerald-600 dark:text-emerald-400'
  } else if (props.tone === 'warning') {
    valueClassName = 'text-amber-600 dark:text-amber-400'
  }

  return (
    <Card size='sm' className='gap-1 py-3'>
      <CardContent className='space-y-0.5'>
        <p className='text-muted-foreground text-xs font-medium'>
          {props.label}
        </p>
        <p
          className={cn(
            'text-xl font-semibold tracking-tight tabular-nums',
            valueClassName
          )}
        >
          {props.value}
        </p>
        {props.sublabel ? (
          <p className='text-muted-foreground text-xs tabular-nums'>
            {props.sublabel}
          </p>
        ) : null}
      </CardContent>
    </Card>
  )
}

function CredentialPoolsSkeleton() {
  return (
    <div className='space-y-4'>
      <div className='grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5'>
        {['pools', 'slots', 'rotation', 'alerts', 'channels'].map((key) => (
          <Skeleton key={key} className='h-20 rounded-xl' />
        ))}
      </div>
      <div className='grid grid-cols-1 gap-4 lg:grid-cols-12'>
        <Skeleton className='h-80 rounded-xl lg:col-span-4' />
        <Skeleton className='h-80 rounded-xl lg:col-span-8' />
      </div>
    </div>
  )
}

export function CredentialPools() {
  const { t, i18n } = useTranslation()
  const intlLocale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const verification = useSecureVerification()

  const [searchQuery, setSearchQuery] = useState('')
  const [statusFilter, setStatusFilter] = useState('all')
  const [providerFilter, setProviderFilter] = useState('all')
  const [selectedPoolId, setSelectedPoolId] = useState<number | null>(null)
  const [pendingConfirm, setPendingConfirm] =
    useState<PendingConfirmAction | null>(null)
  const [weightTarget, setWeightTarget] = useState<WeightEditTarget | null>(
    null
  )

  const poolsQuery = useQuery({
    queryKey: CREDENTIAL_POOLS_QUERY_KEY,
    queryFn: getCredentialPools,
  })

  const actionMutation = useMutation({
    mutationFn: (variables: {
      payload: CredentialPoolActionPayload
      proofToken: string
    }) => executeCredentialPoolAction(variables.payload, variables.proofToken),
    onSuccess: async (_data, variables) => {
      let message = t('Credential pool updated.')
      switch (variables.payload.action) {
        case 'rotate':
          message = t('Credential rotated successfully.')
          break
        case 'drain':
          message = t('Slot is now draining.')
          break
        case 'resume':
          message = t('Slot resumed active routing.')
          break
        case 'weight':
          message = t('Slot weight updated.')
          break
        case 'verify':
          message = t('Credential version verified.')
          break
        case 'retire':
          message = t('Credential version retired.')
          break
      }
      toast.success(message)
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: CREDENTIAL_POOLS_QUERY_KEY,
        }),
        queryClient.invalidateQueries({ queryKey: NODE_SYNC_QUERY_KEY }),
      ])
    },
    onError: async (error) => {
      const code = extractCredentialPoolErrorCode(error)
      const message =
        error instanceof Error && error.message
          ? error.message
          : t('Failed to complete credential pool action.')
      if (code === 'POOL_CONFLICT') {
        await queryClient.invalidateQueries({
          queryKey: CREDENTIAL_POOLS_QUERY_KEY,
        })
        toast.warning(message)
        return
      }
      toast.error(message)
    },
  })

  const data = poolsQuery.data
  const pools = useMemo(() => data?.pools ?? [], [data])

  const stats = useMemo(() => getGlobalPoolStats(pools), [pools])

  const providers = useMemo(() => {
    const distinct = new Set<string>()
    for (const pool of pools) {
      if (pool.provider) distinct.add(pool.provider)
    }
    return [...distinct].sort((a, b) => a.localeCompare(b))
  }, [pools])

  const filteredPools = useMemo(
    () =>
      pools.filter((pool) =>
        matchesPoolFilters(pool, searchQuery, statusFilter, providerFilter)
      ),
    [pools, searchQuery, statusFilter, providerFilter]
  )

  const selectedPool = useMemo(() => {
    if (filteredPools.length === 0) return null
    const matched = filteredPools.find((pool) => pool.id === selectedPoolId)
    return matched ?? filteredPools[0]
  }, [filteredPools, selectedPoolId])

  const hasActiveFilters =
    searchQuery.trim().length > 0 ||
    statusFilter !== 'all' ||
    providerFilter !== 'all'

  const clearFilters = () => {
    setSearchQuery('')
    setStatusFilter('all')
    setProviderFilter('all')
  }

  const handleReload = () => {
    void Promise.all([
      poolsQuery.refetch(),
      queryClient.invalidateQueries({ queryKey: NODE_SYNC_QUERY_KEY }),
    ])
  }

  const getVerificationCopy = (
    action: CredentialPoolAction,
    poolKey: string,
    slotKey: string
  ): { title: string; description: string } => {
    switch (action) {
      case 'rotate':
        return {
          title: t('Verify credential rotation'),
          description: t(
            'Confirm your identity to rotate staged credentials for {{pool}} / {{slot}}.',
            { pool: poolKey, slot: slotKey }
          ),
        }
      case 'drain':
        return {
          title: t('Verify slot drain'),
          description: t(
            'Confirm your identity to drain {{pool}} / {{slot}}.',
            { pool: poolKey, slot: slotKey }
          ),
        }
      case 'resume':
        return {
          title: t('Verify slot resume'),
          description: t(
            'Confirm your identity to resume {{pool}} / {{slot}}.',
            { pool: poolKey, slot: slotKey }
          ),
        }
      case 'weight':
        return {
          title: t('Verify weight change'),
          description: t(
            'Confirm your identity to update routing weight for {{pool}} / {{slot}}.',
            { pool: poolKey, slot: slotKey }
          ),
        }
      case 'verify':
        return {
          title: t('Verify credential check'),
          description: t(
            'Confirm your identity to verify credential material for {{pool}} / {{slot}}.',
            { pool: poolKey, slot: slotKey }
          ),
        }
      case 'retire':
        return {
          title: t('Verify version retirement'),
          description: t(
            'Confirm your identity to permanently retire a draining version in {{pool}} / {{slot}}.',
            { pool: poolKey, slot: slotKey }
          ),
        }
    }
  }

  const runVerifiedAction = async (
    payload: CredentialPoolActionPayload,
    poolKey: string,
    slotKey: string
  ) => {
    const copy = getVerificationCopy(payload.action, poolKey, slotKey)
    const proof = await verification.requestVerification({
      scope: 'credential_pool.manage',
      context: payload,
      title: copy.title,
      description: copy.description,
    })
    if (!proof) return
    try {
      await actionMutation.mutateAsync({
        payload,
        proofToken: proof.proof_token,
      })
    } catch {
      // Mutation onError already surfaces the safe error message and conflict refresh.
    }
  }

  const handleConfirmAction = (pending: PendingConfirmAction) => {
    setPendingConfirm(null)
    const payload =
      (pending.action === 'verify' || pending.action === 'retire') &&
      pending.version
        ? buildVersionActionPayload(
            pending.action,
            pending.pool,
            pending.slot,
            pending.version
          )
        : buildSlotActionPayload(
            pending.action as 'rotate' | 'drain' | 'resume',
            pending.pool,
            pending.slot
          )
    void runVerifiedAction(
      payload,
      pending.pool.pool_key,
      pending.slot.slot_key
    )
  }

  const handleSubmitWeight = (target: WeightEditTarget, weight: number) => {
    setWeightTarget(null)
    const payload = buildSlotActionPayload(
      'weight',
      target.pool,
      target.slot,
      weight
    )
    void runVerifiedAction(payload, target.pool.pool_key, target.slot.slot_key)
  }

  const handleRequestSlotAction = (
    action: 'rotate' | 'drain' | 'resume',
    slot: CredentialPoolSlot
  ) => {
    if (!selectedPool) return
    setPendingConfirm({ action, pool: selectedPool, slot })
  }

  const handleRequestVersionAction = (
    action: 'verify' | 'retire',
    slot: CredentialPoolSlot,
    version: CredentialPoolVersion
  ) => {
    if (!selectedPool) return
    setPendingConfirm({ action, pool: selectedPool, slot, version })
  }

  let statusFilterLabel = t('All statuses')
  if (statusFilter === 'active') statusFilterLabel = t('Active')
  else if (statusFilter === 'draining') statusFilterLabel = t('Draining')
  else if (statusFilter === 'disabled') statusFilterLabel = t('Disabled')

  const providerFilterLabel =
    providerFilter === 'all' ? t('All providers') : providerFilter

  let mainContent: ReactNode
  if (poolsQuery.isLoading) {
    mainContent = <CredentialPoolsSkeleton />
  } else if (poolsQuery.isError && !data) {
    mainContent = (
      <ErrorState
        title={t('Failed to load credential pools')}
        description={
          poolsQuery.error instanceof Error
            ? poolsQuery.error.message
            : undefined
        }
        onRetry={() => void poolsQuery.refetch()}
      />
    )
  } else {
    mainContent = (
      <div className='space-y-4'>
        {data && !data.enabled ? (
          <Alert>
            <ShieldAlert aria-hidden='true' />
            <AlertTitle>{t('Credential pools are disabled')}</AlertTitle>
            <AlertDescription>
              {t(
                'This server is running with credential pool management disabled. You can inspect state, but all write actions are disabled.'
              )}
            </AlertDescription>
          </Alert>
        ) : null}

        {poolsQuery.isError && data ? (
          <Alert variant='destructive'>
            <AlertTriangle aria-hidden='true' />
            <AlertTitle>{t('Refresh failed')}</AlertTitle>
            <AlertDescription>
              {poolsQuery.error instanceof Error
                ? poolsQuery.error.message
                : t('Unable to refresh credential pools.')}
            </AlertDescription>
          </Alert>
        ) : null}

        {data ? (
          <div className='flex flex-wrap items-center gap-2 text-xs'>
            <Badge variant={data.enabled ? 'secondary' : 'outline'}>
              {data.enabled
                ? t('Pool routing: Enabled')
                : t('Pool routing: Disabled')}
            </Badge>
            <Badge variant={data.health_enforce ? 'secondary' : 'outline'}>
              {data.health_enforce
                ? t('Health enforcement: On')
                : t('Health enforcement: Observe only')}
            </Badge>
            <Badge variant={data.safe_retry ? 'secondary' : 'outline'}>
              {data.safe_retry
                ? t('Safe retry: Enabled')
                : t('Safe retry: Off')}
            </Badge>
          </div>
        ) : null}

        <div className='grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5'>
          <StatCard
            label={t('Pools')}
            value={formatNumber(stats.totalPools, intlLocale)}
            sublabel={t('{{count}} active', {
              count: stats.activePools,
            })}
          />
          <StatCard
            label={t('Active slots')}
            value={formatNumber(stats.activeSlots, intlLocale)}
            sublabel={t('{{total}} total slots', {
              total: stats.totalSlots,
            })}
          />
          <StatCard
            label={t('Rotation ready')}
            value={formatNumber(stats.rotationReadySlots, intlLocale)}
            tone={stats.rotationReadySlots > 0 ? 'success' : 'default'}
          />
          <StatCard
            label={t('Health alerts')}
            value={formatNumber(stats.healthAlertSlots, intlLocale)}
            tone={stats.healthAlertSlots > 0 ? 'warning' : 'default'}
          />
          <StatCard
            label={t('Bound channels')}
            value={formatNumber(stats.boundChannels, intlLocale)}
          />
        </div>

        {pools.length === 0 ? (
          <EmptyState
            bordered
            icon={KeyRound}
            title={t('No credential pools configured')}
            description={t(
              'Credential pools are managed via server configuration. Reload this page after configuring pools.'
            )}
            action={
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={handleReload}
              >
                {t('Reload')}
              </Button>
            }
          />
        ) : (
          <>
            <div className='flex flex-col gap-2 sm:flex-row sm:items-center'>
              <div className='relative flex-1'>
                <Search
                  className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2'
                  aria-hidden='true'
                />
                <Input
                  value={searchQuery}
                  onChange={(event) => setSearchQuery(event.target.value)}
                  placeholder={t(
                    'Search pools, slots, models, origins, or channels...'
                  )}
                  aria-label={t('Search credential pools')}
                  className='pr-8 pl-8'
                />
                {searchQuery ? (
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-xs'
                    onClick={() => setSearchQuery('')}
                    aria-label={t('Clear search')}
                    className='absolute top-1/2 right-1.5 -translate-y-1/2'
                  >
                    <X className='size-3.5' aria-hidden='true' />
                  </Button>
                ) : null}
              </div>

              <div className='flex flex-wrap items-center gap-2'>
                <Select
                  value={statusFilter}
                  onValueChange={(value) => setStatusFilter(value ?? 'all')}
                >
                  <SelectTrigger
                    aria-label={t('Filter by status')}
                    className='w-full sm:w-36'
                  >
                    <SelectValue>
                      <span className='truncate'>{statusFilterLabel}</span>
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      <SelectItem value='all'>{t('All statuses')}</SelectItem>
                      <SelectItem value='active'>{t('Active')}</SelectItem>
                      <SelectItem value='draining'>{t('Draining')}</SelectItem>
                      <SelectItem value='disabled'>{t('Disabled')}</SelectItem>
                    </SelectGroup>
                  </SelectContent>
                </Select>

                <Select
                  value={providerFilter}
                  onValueChange={(value) => setProviderFilter(value ?? 'all')}
                >
                  <SelectTrigger
                    aria-label={t('Filter by provider')}
                    className='w-full sm:w-40'
                  >
                    <SelectValue>
                      <span className='truncate'>{providerFilterLabel}</span>
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      <SelectItem value='all'>{t('All providers')}</SelectItem>
                      {providers.map((provider) => (
                        <SelectItem key={provider} value={provider}>
                          {provider}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>

                {hasActiveFilters ? (
                  <Button
                    type='button'
                    variant='ghost'
                    size='sm'
                    onClick={clearFilters}
                  >
                    {t('Reset')}
                  </Button>
                ) : null}
              </div>
            </div>

            <div className='grid grid-cols-1 gap-4 lg:grid-cols-12'>
              <div className='lg:col-span-4'>
                <PoolOverviewList
                  pools={filteredPools}
                  totalPoolCount={pools.length}
                  selectedPoolId={selectedPool?.id ?? null}
                  onSelectPool={setSelectedPoolId}
                  hasActiveFilters={hasActiveFilters}
                  onClearFilters={clearFilters}
                />
              </div>

              <div className='min-w-0 lg:col-span-8'>
                {selectedPool ? (
                  <PoolDetailPanel
                    key={selectedPool.id}
                    pool={selectedPool}
                    featureEnabled={Boolean(data?.enabled)}
                    isActionPending={
                      actionMutation.isPending || poolsQuery.isFetching
                    }
                    onRequestSlotAction={handleRequestSlotAction}
                    onRequestWeightEdit={(slot) =>
                      setWeightTarget({ pool: selectedPool, slot })
                    }
                    onRequestVersionAction={handleRequestVersionAction}
                  />
                ) : (
                  <EmptyState
                    bordered
                    icon={KeyRound}
                    title={t('Select a credential pool')}
                    description={t(
                      'Choose a pool from the list or clear filters to inspect its slots and channels.'
                    )}
                  />
                )}
              </div>
            </div>
          </>
        )}
      </div>
    )
  }

  return (
    <TooltipProvider>
      <SectionPageLayout>
        <SectionPageLayout.Title>
          <span className='inline-flex min-w-0 items-center gap-2'>
            <span className='truncate'>{t('Credential pools')}</span>
            <Badge variant='outline' className='shrink-0'>
              Root
            </Badge>
          </span>
        </SectionPageLayout.Title>

        <SectionPageLayout.Actions>
          <NodeSyncIndicator topics={SYNC_TOPICS} />
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={handleReload}
            disabled={poolsQuery.isFetching}
          >
            <RefreshCw
              className={cn(
                'size-3.5',
                poolsQuery.isFetching && 'animate-spin'
              )}
              aria-hidden='true'
            />
            {t('Reload')}
          </Button>
        </SectionPageLayout.Actions>

        <SectionPageLayout.Content>{mainContent}</SectionPageLayout.Content>
      </SectionPageLayout>

      <ActionConfirmDialog
        pending={pendingConfirm}
        isLoading={actionMutation.isPending}
        onClose={() => setPendingConfirm(null)}
        onConfirm={handleConfirmAction}
      />

      <EditWeightDialog
        target={weightTarget}
        isLoading={actionMutation.isPending}
        onClose={() => setWeightTarget(null)}
        onSubmit={handleSubmitWeight}
      />

      <SecureVerificationDialog {...verification.dialogProps} />
    </TooltipProvider>
  )
}
