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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'
import { addTimeToDate } from '@/lib/time'

import {
  createInviteCode,
  getAvailableGroups,
  getInviteCode,
  updateInviteCode,
} from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  INVITE_CODE_FORM_DEFAULT_VALUES,
  getInviteCodeFormSchema,
  transformFormValuesToCreatePayload,
  transformFormValuesToUpdatePayload,
  transformInviteCodeToFormDefaults,
  type InviteCodeFormValues,
} from '../lib'
import type { InviteCode } from '../types'
import { useInviteCodes } from './invite-codes-provider'

type InviteCodesMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: InviteCode
}

export function InviteCodesMutateDrawer(props: InviteCodesMutateDrawerProps) {
  const { t } = useTranslation()
  const isUpdate = !!props.currentRow
  const inviteCodeId = props.currentRow?.id
  const { triggerRefresh } = useInviteCodes()
  const [isSubmitting, setIsSubmitting] = useState(false)

  const {
    data: groupsData,
    isError: groupsFailed,
    refetch: reloadGroups,
    isLoading: loadingGroups,
  } = useQuery({
    queryKey: ['invite-code-groups'],
    queryFn: async () => requireServerSuccess(await getAvailableGroups()),
    staleTime: 5 * 60 * 1000,
    enabled: props.open,
  })

  const {
    data: loadedInviteCode,
    isLoading: isLoadingRecord,
    isError: isLoadError,
    refetch: reloadRecord,
  } = useQuery({
    queryKey: ['invite-code', inviteCodeId],
    queryFn: async () => {
      if (inviteCodeId === undefined) return null
      const result = requireServerSuccess(await getInviteCode(inviteCodeId))
      return result.data ?? null
    },
    enabled: props.open && isUpdate && inviteCodeId !== undefined,
    gcTime: 0,
    refetchOnWindowFocus: false,
  })

  const groupOptions = useMemo(() => {
    const rawGroups = groupsData?.data ?? []
    return rawGroups
      .filter((group) => group && group !== 'auto')
      .map((group) => ({ value: group, label: group }))
  }, [groupsData])

  const schema = useMemo(
    () =>
      getInviteCodeFormSchema(t, {
        isUpdate,
        minMaxUses: loadedInviteCode?.used_count,
      }),
    [t, isUpdate, loadedInviteCode?.used_count]
  )

  const form = useForm<InviteCodeFormValues>({
    resolver: zodResolver(schema),
    defaultValues: INVITE_CODE_FORM_DEFAULT_VALUES,
  })

  const countValue = useWatch({ control: form.control, name: 'count' })

  useEffect(() => {
    if (!props.open || !isUpdate) {
      form.reset(INVITE_CODE_FORM_DEFAULT_VALUES)
      return
    }
    if (loadedInviteCode && loadedInviteCode.id === inviteCodeId) {
      form.reset(transformInviteCodeToFormDefaults(loadedInviteCode))
    }
  }, [props.open, isUpdate, inviteCodeId, loadedInviteCode, form])

  const isUpdateReady =
    !isUpdate ||
    (!isLoadingRecord && !isLoadError && loadedInviteCode?.id === inviteCodeId)

  const loading = isLoadingRecord || loadingGroups
  const unavailable = groupsFailed || !isUpdateReady

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    const newDate = addTimeToDate(months, days, hours)
    form.setValue('expired_time', newDate ?? null)
  }

  const onSubmit = async (values: InviteCodeFormValues) => {
    if (isSubmitting || !isUpdateReady) return
    if (!groupOptions.some((option) => option.value === values.group)) {
      form.setError('group', { message: t('Please select a user group') })
      return
    }

    setIsSubmitting(true)
    try {
      if (isUpdate && props.currentRow) {
        const result = await updateInviteCode(
          transformFormValuesToUpdatePayload(props.currentRow.id, values)
        )
        if (result.success) {
          toast.success(t(SUCCESS_MESSAGES.UPDATED))
          props.onOpenChange(false)
          triggerRefresh()
        } else {
          handleServerError(result, t(ERROR_MESSAGES.UPDATE_FAILED))
        }
      } else {
        const result = await createInviteCode(
          transformFormValuesToCreatePayload(values)
        )
        if (result.success) {
          const createdCount = result.data?.length ?? values.count
          toast.success(
            createdCount > 1
              ? t('Successfully created {{count}} invitation codes', {
                  count: createdCount,
                })
              : t(SUCCESS_MESSAGES.CREATED)
          )
          props.onOpenChange(false)
          triggerRefresh()
        } else {
          handleServerError(result, t(ERROR_MESSAGES.CREATE_FAILED))
        }
      }
    } catch (error) {
      handleServerError(
        error,
        isUpdate
          ? t(ERROR_MESSAGES.UPDATE_FAILED)
          : t(ERROR_MESSAGES.CREATE_FAILED)
      )
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <Sheet
      open={props.open}
      onOpenChange={(open) => {
        if (!isSubmitting) props.onOpenChange(open)
      }}
    >
      <SheetContent className={sideDrawerContentClassName()}>
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {isUpdate ? t('Edit Invitation Code') : t('Create Invitation Code')}
          </SheetTitle>
          <SheetDescription>
            {isUpdate
              ? t(
                  'Update the invitation code settings and its bound user group.'
                )
              : t(
                  'Create custom or randomly generated invitation codes bound to a user group.'
                )}
          </SheetDescription>
        </SheetHeader>

        {loading && <LoadingState />}
        {!loading && unavailable && (
          <ErrorState
            title={t(ERROR_MESSAGES.LOAD_FAILED)}
            onRetry={() => {
              if (groupsFailed) void reloadGroups()
              if (!isUpdateReady) void reloadRecord()
            }}
          />
        )}
        {!loading && !unavailable && (
          <Form {...form}>
            <form
              id='invite-code-form'
              onSubmit={form.handleSubmit(onSubmit)}
              className={sideDrawerFormClassName()}
            >
              <SideDrawerSection>
                <FormField
                  control={form.control}
                  name='code'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Invitation Code')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          placeholder={
                            isUpdate
                              ? t('Enter invitation code')
                              : t('Leave empty to auto-generate')
                          }
                          disabled={!isUpdate && countValue > 1}
                          autoComplete='off'
                        />
                      </FormControl>
                      <FormDescription>
                        {!isUpdate && countValue > 1
                          ? t(
                              'Random codes will be generated automatically when creating multiple codes.'
                            )
                          : t(
                              '4–64 characters: letters, numbers, hyphens, or underscores.'
                            )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='name'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Name')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          placeholder={t('Optional label or remark')}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='group'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('User Group')}</FormLabel>
                      <FormControl>
                        <Combobox
                          options={groupOptions}
                          value={field.value}
                          onValueChange={(value) => field.onChange(value ?? '')}
                          placeholder={t('Select a user group')}
                          className='w-full'
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Users registering with this code will be assigned to this group.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </SideDrawerSection>

              <SideDrawerSection>
                {!isUpdate && (
                  <FormField
                    control={form.control}
                    name='count'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Quantity')}</FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={1}
                            max={100}
                            required
                            value={Number.isNaN(field.value) ? '' : field.value}
                            onChange={(event) => {
                              const nextCount = event.target.valueAsNumber
                              field.onChange(nextCount)
                              if (nextCount > 1 && form.getValues('code')) {
                                form.setValue('code', '')
                              }
                            }}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Number of invitation codes to generate (1–100).')}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                )}

                <FormField
                  control={form.control}
                  name='max_uses'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Maximum Uses')}</FormLabel>
                      <FormControl>
                        <Input
                          type='number'
                          min={0}
                          max={2147483647}
                          required
                          value={Number.isNaN(field.value) ? '' : field.value}
                          onChange={(event) =>
                            field.onChange(event.target.valueAsNumber)
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {t('Set to 0 for unlimited uses.')}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='expired_time'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Expiration Time')}</FormLabel>
                      <FormControl>
                        <DateTimePicker
                          value={field.value ?? undefined}
                          onChange={(date) => field.onChange(date ?? null)}
                          placeholder={t('Never expires')}
                        />
                      </FormControl>
                      <div className='flex flex-wrap gap-1.5 pt-1'>
                        <Button
                          type='button'
                          variant='outline'
                          size='xs'
                          onClick={() => form.setValue('expired_time', null)}
                        >
                          {t('Never')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='xs'
                          onClick={() => handleSetExpiry(0, 7, 0)}
                        >
                          {t('7 Days')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='xs'
                          onClick={() => handleSetExpiry(1, 0, 0)}
                        >
                          {t('1 Month')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='xs'
                          onClick={() => handleSetExpiry(12, 0, 0)}
                        >
                          {t('1 Year')}
                        </Button>
                      </div>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </SideDrawerSection>
            </form>
          </Form>
        )}

        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose
            render={<Button variant='outline' disabled={isSubmitting} />}
          >
            {t('Cancel')}
          </SheetClose>
          <Button
            type='submit'
            form='invite-code-form'
            disabled={isSubmitting || loading || unavailable}
          >
            {isSubmitting ? t('Saving...') : t('Save')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
