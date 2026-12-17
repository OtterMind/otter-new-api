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
import type { Table as TanstackTable } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { DISABLED_ROW_MOBILE, MobileCardList } from '@/components/data-table'

import { isInviteCodeInactive } from '../lib'
import type { InviteCode } from '../types'

interface InviteCodesMobileListProps {
  table: TanstackTable<InviteCode>
  isLoading: boolean
}

export function InviteCodesMobileList(props: InviteCodesMobileListProps) {
  const { t } = useTranslation()
  return (
    <MobileCardList
      table={props.table}
      isLoading={props.isLoading}
      emptyTitle={t('No Invitation Codes Found')}
      emptyDescription={t(
        'No invitation codes available. Create your first invitation code to get started.'
      )}
      getRowClassName={(row) =>
        isInviteCodeInactive(row.original) ? DISABLED_ROW_MOBILE : undefined
      }
    />
  )
}
