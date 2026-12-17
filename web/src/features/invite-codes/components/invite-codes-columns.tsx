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
import type { ColumnDef } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { GroupBadge } from '@/components/group-badge'
import { StatusBadge } from '@/components/status-badge'
import { TableId } from '@/components/table-id'
import { Checkbox } from '@/components/ui/checkbox'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import { INVITE_CODE_STATUSES } from '../constants'
import {
  isInviteCodeExhausted,
  isInviteCodeExpired,
  isTimestampExpired,
} from '../lib'
import type { InviteCode } from '../types'
import { DataTableRowActions } from './data-table-row-actions'

function renderInviteCodeStatus(
  inviteCode: InviteCode,
  t: (key: string) => string
) {
  if (isInviteCodeExpired(inviteCode)) {
    return (
      <StatusBadge
        label={t('Expired')}
        variant='warning'
        copyable={false}
        className='-ml-1.5'
      />
    )
  }
  if (isInviteCodeExhausted(inviteCode)) {
    return (
      <StatusBadge
        label={t('Exhausted')}
        variant='neutral'
        copyable={false}
        className='-ml-1.5'
      />
    )
  }
  const config = INVITE_CODE_STATUSES[inviteCode.status]
  if (!config) return null
  return (
    <StatusBadge
      label={t(config.labelKey)}
      variant={config.variant}
      copyable={false}
      className='-ml-1.5'
    />
  )
}

export function useInviteCodesColumns(): ColumnDef<InviteCode>[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  return [
    {
      id: 'select',
      header: ({ table }) => (
        <Checkbox
          checked={table.getIsAllPageRowsSelected()}
          indeterminate={table.getIsSomePageRowsSelected()}
          onCheckedChange={(value) => table.toggleAllPageRowsSelected(!!value)}
          aria-label={t('Select all')}
          className='translate-y-[2px]'
        />
      ),
      cell: ({ row }) => (
        <Checkbox
          checked={row.getIsSelected()}
          onCheckedChange={(value) => row.toggleSelected(!!value)}
          aria-label={t('Select row')}
          className='translate-y-[2px]'
        />
      ),
      enableSorting: false,
      enableHiding: false,
      size: 40,
    },
    {
      accessorKey: 'id',
      header: t('ID'),
      meta: { mobileHidden: true },
      cell: ({ row }) => (
        <TableId value={row.getValue('id') as number} className='w-[60px]' />
      ),
      size: 80,
    },
    {
      accessorKey: 'code',
      header: t('Invitation Code'),
      meta: { mobileTitle: true },
      cell: ({ row }) => {
        const code = row.original.code
        return (
          <div className='flex items-center gap-1.5'>
            <code className='bg-muted truncate rounded px-1.5 py-0.5 font-mono text-xs'>
              {code}
            </code>
            <CopyButton
              value={code}
              size='icon'
              className='size-8'
              variant='ghost'
              tooltip={t('Copy invitation code')}
              aria-label={t('Copy invitation code')}
            />
          </div>
        )
      },
      size: 220,
    },
    {
      accessorKey: 'name',
      header: t('Name'),
      cell: ({ row }) => {
        const name = row.original.name
        if (!name) {
          return <span className='text-muted-foreground text-sm'>-</span>
        }
        return <span className='block truncate font-medium'>{name}</span>
      },
      size: 160,
    },
    {
      accessorKey: 'group',
      header: t('User Group'),
      cell: ({ row }) => (
        <GroupBadge group={row.original.group} className='-ml-1.5' />
      ),
      size: 140,
    },
    {
      accessorKey: 'status',
      header: t('Status'),
      meta: { mobileBadge: true },
      cell: ({ row }) => renderInviteCodeStatus(row.original, t),
      size: 120,
    },
    {
      id: 'usage',
      header: t('Usage'),
      cell: ({ row }) => {
        const { used_count: usedCount, max_uses: maxUses } = row.original
        const formattedUsed = formatNumber(usedCount, locale)
        const limitLabel =
          maxUses > 0 ? formatNumber(maxUses, locale) : t('Unlimited')
        return (
          <span className='font-mono text-sm tabular-nums'>
            {formattedUsed} / {limitLabel}
          </span>
        )
      },
      size: 140,
    },
    {
      accessorKey: 'expired_time',
      header: t('Expires'),
      meta: { mobileHidden: true },
      cell: ({ row }) => {
        const expiredTime = row.original.expired_time
        if (expiredTime === 0) {
          return (
            <StatusBadge
              label={t('Never')}
              variant='neutral'
              copyable={false}
              className='-ml-1.5'
            />
          )
        }
        const isExpired = isTimestampExpired(expiredTime)
        return (
          <div
            className={`min-w-[160px] font-mono text-sm ${isExpired ? 'text-destructive' : ''}`}
          >
            {formatTimestampToDate(expiredTime)}
          </div>
        )
      },
      size: 180,
    },
    {
      accessorKey: 'created_time',
      header: t('Created'),
      meta: { mobileHidden: true },
      cell: ({ row }) => (
        <div className='min-w-[160px] font-mono text-sm'>
          {formatTimestampToDate(row.original.created_time)}
        </div>
      ),
      size: 180,
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: ({ row }) => <DataTableRowActions row={row} />,
      enableSorting: false,
      enableHiding: false,
      size: 90,
    },
  ]
}
