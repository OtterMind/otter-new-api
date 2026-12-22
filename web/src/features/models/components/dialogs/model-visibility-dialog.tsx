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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { getGroups } from '@/features/users/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { updateModelVisibility } from '../../api'
import type { Model, ModelVisibility } from '../../types'

type Props = {
  models: Pick<Model, 'model_name' | 'visibility'>[]
  onClose: () => void
  onSuccess?: () => void
}

export function ModelVisibilityDialog(props: Props) {
  const { t } = useTranslation()
  const id = useId()
  const client = useQueryClient()
  const current =
    props.models.length === 1 ? props.models[0].visibility : undefined
  const [mode, setMode] = useState<ModelVisibility['mode'] | ''>(
    current?.mode ?? ''
  )
  const [groups, setGroups] = useState(current?.groups ?? [])
  const groupQuery = useQuery({
    queryKey: ['groups'],
    enabled: mode === 'groups',
    queryFn: async () => requireServerSuccess(await getGroups()),
  })
  const names = (groupQuery.data?.data ?? [])
    .filter((name) => name && name !== 'auto')
    .sort()
  const missing = groups.find((name) => !names.includes(name))
  const save = useMutation({
    mutationFn: async (visibility: ModelVisibility) =>
      requireServerSuccess(
        await updateModelVisibility(
          props.models.map((model) => model.model_name),
          visibility
        )
      ),
    onSuccess: async () => {
      await Promise.all(
        [
          'models',
          'pricing',
          'rankings',
          'perf-metrics',
          'perf-metrics-summary',
          'user-models',
          'user-models-ccswitch',
        ].map((key) => client.invalidateQueries({ queryKey: [key] }))
      )
      toast.success(t('Setting updated successfully'))
      props.onSuccess?.()
      props.onClose()
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })
  const options = [
    { value: 'public', label: t('Public catalog') },
    { value: 'authenticated', label: t('Signed-in users') },
    { value: 'groups', label: t('Selected groups') },
    { value: 'hidden', label: t('Access blocked') },
  ] as const
  const ready =
    mode !== '' &&
    (mode !== 'groups' ||
      (groupQuery.isSuccess && groups.length > 0 && !missing))
  function submit() {
    if (!ready || !mode || save.isPending) return
    save.mutate(mode === 'groups' ? { mode, groups } : { mode })
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.onClose()
      }}
      title={t('Model access')}
      description={t(
        'Replace the access rules for these models in the model square and API. Channel permissions and discounts stay unchanged.'
      )}
      contentClassName='sm:max-w-md'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            variant='outline'
            disabled={save.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button disabled={!ready || save.isPending} onClick={submit}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <ul className='bg-muted max-h-28 overflow-y-auto rounded-md p-3 font-mono text-xs break-all'>
        {props.models.map((model) => (
          <li key={model.model_name}>{model.model_name}</li>
        ))}
      </ul>
      <RadioGroup
        aria-label={t('Model access')}
        value={mode}
        disabled={save.isPending}
        onValueChange={(value) => setMode(value as ModelVisibility['mode'])}
      >
        {options.map((option) => (
          <div key={option.value} className='flex items-center gap-2'>
            <RadioGroupItem value={option.value} id={id + option.value} />
            <Label htmlFor={id + option.value}>{option.label}</Label>
          </div>
        ))}
      </RadioGroup>
      {mode === 'groups' && (
        <>
          {groupQuery.isError ? (
            <div role='alert' className='flex items-center justify-between'>
              {t('Failed to load settings')}
              <Button
                variant='outline'
                onClick={() => void groupQuery.refetch()}
              >
                {t('Retry')}
              </Button>
            </div>
          ) : (
            <MultiSelect
              placeholder={t('Select groups')}
              options={names.map((name) => ({ label: name, value: name }))}
              selected={groups}
              onChange={setGroups}
              disabled={!groupQuery.isSuccess || save.isPending}
            />
          )}
          {missing && groupQuery.isSuccess && (
            <p role='alert' className='text-destructive text-sm'>
              {t('Group {{group}} does not exist', { group: missing })}
            </p>
          )}
        </>
      )}
      {mode === 'hidden' && (
        <p className='text-destructive text-sm'>
          {t('Hidden from the model square and blocked for API requests.')}
        </p>
      )}
    </Dialog>
  )
}
