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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { getGroups } from '@/features/users/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getGuestDisplayGroup, updateGuestDisplayGroup } from '../../api'

const guestGroupKey = ['guest-display-group'] as const

export function GuestDisplayGroupDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [draft, setDraft] = useState<string | null>(null)
  const current = useQuery({
    queryKey: guestGroupKey,
    queryFn: async () =>
      requireServerSuccess(await getGuestDisplayGroup()).data,
  })
  const groups = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
  })
  const save = useMutation({
    mutationFn: async (group: string) =>
      requireServerSuccess(await updateGuestDisplayGroup(group)).data,
    onSuccess: (group) => {
      client.setQueryData(guestGroupKey, group)
      void client.invalidateQueries({ queryKey: ['pricing'] })
      void client.invalidateQueries({ queryKey: ['system-options'] })
      toast.success(t('Setting updated successfully'))
      onClose()
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })
  const ready =
    current.isSuccess &&
    groups.isSuccess &&
    !current.isFetching &&
    !save.isPending
  const value = draft ?? current.data ?? ''
  const names = (groups.data?.data ?? [])
    .filter((name) => name && name !== 'auto')
    .sort()
  const missing = groups.isSuccess && value !== '' && !names.includes(value)
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose()
      }}
      title={t('Guest display group')}
      description={t(
        'Show the selected group’s model discounts on public models for signed-out visitors. This does not change access or billing.'
      )}
      contentHeight='auto'
      contentClassName='sm:max-w-md'
      bodyClassName='space-y-3'
      footer={
        <>
          <Button variant='outline' disabled={save.isPending} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button
            disabled={!ready || missing || value === current.data}
            onClick={() => save.mutate(value)}
          >
            {t('Save')}
          </Button>
        </>
      }
    >
      {current.isError || groups.isError ? (
        <div role='alert' className='flex items-center justify-between gap-2'>
          {t('Failed to load settings')}
          <Button
            variant='outline'
            size='sm'
            onClick={() => {
              void current.refetch()
              void groups.refetch()
            }}
          >
            {t('Retry')}
          </Button>
        </div>
      ) : (
        <Combobox
          aria-label={t('Guest display group')}
          disabled={!ready}
          options={[
            { value: '', label: t('Disabled') },
            ...names.map((name) => ({ value: name, label: name })),
          ]}
          value={value}
          onValueChange={setDraft}
        />
      )}
      {missing && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Group {{group}} does not exist', { group: value })}
        </p>
      )}
    </Dialog>
  )
}
