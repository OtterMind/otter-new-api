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
import { useQuery } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
  DataTablePage,
  useDataTable,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { useMediaQuery } from '@/hooks'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { getAvailableGroups, getInviteCodes, searchInviteCodes } from '../api'
import { ERROR_MESSAGES, getInviteCodeStatusOptions } from '../constants'
import { isInviteCodeInactive } from '../lib'
import { DataTableBulkActions } from './data-table-bulk-actions'
import { useInviteCodesColumns } from './invite-codes-columns'
import { InviteCodesMobileList } from './invite-codes-mobile-list'

const route = getRouteApi('/_authenticated/invite-codes/')

export function InviteCodesTable() {
  const { t } = useTranslation()
  const columns = useInviteCodesColumns()
  const [globalFilter, setGlobalFilter] = useState('')
  const isMobile = useMediaQuery('(max-width: 640px)')

  const {
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPage: 1, defaultPageSize: isMobile ? 10 : 20 },
    globalFilter: { enabled: false },
    columnFilters: [
      { columnId: 'group', searchKey: 'group', type: 'array' },
      { columnId: 'status', searchKey: 'status', type: 'array' },
    ],
  })

  const groupFilter =
    (columnFilters.find((filter) => filter.id === 'group')?.value as
      | string[]
      | undefined) ?? []
  const groupFilterValue = groupFilter[0] ?? ''

  const statusFilter =
    (columnFilters.find((filter) => filter.id === 'status')?.value as
      | string[]
      | undefined) ?? []
  const statusFilterValue = statusFilter[0] ?? ''

  const { data: groupsData } = useQuery({
    queryKey: ['invite-code-groups'],
    queryFn: async () => requireServerSuccess(await getAvailableGroups()),
    staleTime: 5 * 60 * 1000,
  })

  const groupOptions = useMemo(() => {
    const rawGroups = groupsData?.data ?? []
    return rawGroups
      .filter((group) => group && group !== 'auto')
      .map((group) => ({ label: group, value: group }))
  }, [groupsData])

  const { data, isLoading, isFetching, isError, refetch } = useQuery({
    queryKey: [
      'invite-codes',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      groupFilterValue,
      statusFilterValue,
    ],
    queryFn: async () => {
      const hasFilter = Boolean(globalFilter?.trim())
      const hasGroupFilter = groupFilterValue !== ''
      const hasStatusFilter = statusFilterValue !== ''
      const params = {
        p: pagination.pageIndex + 1,
        page_size: pagination.pageSize,
      }

      const result =
        hasFilter || hasGroupFilter || hasStatusFilter
          ? await searchInviteCodes({
              ...params,
              keyword: globalFilter,
              group: groupFilterValue,
              status: statusFilterValue,
            })
          : await getInviteCodes(params)

      if (!result.success) {
        throw createServerError(
          result,
          t(
            hasFilter || hasGroupFilter || hasStatusFilter
              ? ERROR_MESSAGES.SEARCH_FAILED
              : ERROR_MESSAGES.LOAD_FAILED
          )
        )
      }

      return {
        items: result.data?.items || [],
        total: result.data?.total || 0,
      }
    },
    gcTime: 0,
  })

  const inviteCodes = data?.items || []

  const { table } = useDataTable({
    data: inviteCodes,
    columns,
    enableRowSelection: true,
    getRowId: (row) => String(row.id),
    columnFilters,
    globalFilter,
    pagination,
    onPaginationChange,
    onGlobalFilterChange: (next) => {
      setGlobalFilter(next)
      if (pagination.pageIndex !== 0) {
        onPaginationChange({ ...pagination, pageIndex: 0 })
      }
    },
    onColumnFiltersChange,
    manualPagination: true,
    manualFiltering: true,
    totalCount: data?.total || 0,
    ensurePageInRange,
  })

  const statusOptions = useMemo(() => getInviteCodeStatusOptions(t), [t])

  if (isError) {
    return (
      <ErrorState
        title={t(ERROR_MESSAGES.LOAD_FAILED)}
        onRetry={() => void refetch()}
      />
    )
  }
  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={isLoading}
      isFetching={isFetching}
      emptyTitle={t('No Invitation Codes Found')}
      emptyDescription={t(
        'No invitation codes available. Create your first invitation code to get started.'
      )}
      skeletonKeyPrefix='invite-codes-skeleton'
      applyHeaderSize
      toolbarProps={{
        searchPlaceholder: t('Filter by code, name, or ID...'),
        searchDebounceMs: 500,
        filters: [
          {
            columnId: 'group',
            title: t('User Group'),
            options: groupOptions,
            singleSelect: true,
          },
          {
            columnId: 'status',
            title: t('Status'),
            options: statusOptions,
            singleSelect: true,
          },
        ],
      }}
      mobile={<InviteCodesMobileList table={table} isLoading={isLoading} />}
      getRowClassName={(row, { isMobile: mobile }) => {
        if (!isInviteCodeInactive(row.original)) return undefined
        return mobile ? DISABLED_ROW_MOBILE : DISABLED_ROW_DESKTOP
      }}
      bulkActions={<DataTableBulkActions table={table} />}
    />
  )
}
