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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Ticket } from 'lucide-react'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { TitledCard } from '@/components/ui/titled-card'
import { ROLE } from '@/lib/roles'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { applyInviteCode } from '../api'
import { inviteCodeSchema } from '../lib/invite-code'
import type { UserProfile } from '../types'

type InviteCodeCardProps = {
  profile: UserProfile | null
  onApplied: () => Promise<void>
}

export function InviteCodeCard(props: InviteCodeCardProps) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [pendingCode, setPendingCode] = useState('')
  const form = useForm<z.infer<typeof inviteCodeSchema>>({
    resolver: zodResolver(inviteCodeSchema),
    defaultValues: { code: '' },
  })
  const apply = useMutation({
    mutationFn: applyInviteCode,
    gcTime: 0,
    retry: false,
    onSuccess: (group) => {
      const auth = useAuthStore.getState().auth
      if (auth.user && auth.user.id === props.profile?.id) {
        auth.setUser({ ...auth.user, group })
      }
      void props.onApplied()
      form.reset()
      toast.success(t('Joined group {{group}}', { group }))
      for (const key of [
        'pricing',
        'user-models',
        'user-models-ccswitch',
        'user-groups',
        'playground-groups',
        'playground-models',
        'rankings',
        'perf-metrics',
        'perf-metrics-summary',
        'dashboard',
      ]) {
        void client.invalidateQueries({ queryKey: [key] })
      }
    },
    onError: (error) => {
      form.setError('code', { message: getServerErrorMessage(error) })
    },
    onSettled: () => setPendingCode(''),
  })

  if (
    apply.isSuccess ||
    props.profile?.role !== ROLE.USER ||
    props.profile.group !== 'default' ||
    props.profile.status !== 1
  ) {
    return null
  }

  return (
    <TitledCard
      title={t('Invitation Code')}
      description={t(
        'If you skipped this step at sign-up, enter your code to join its group.'
      )}
      icon={<Ticket className='size-4' />}
      disableHoverEffect
    >
      <Form {...form}>
        <form onSubmit={form.handleSubmit(({ code }) => setPendingCode(code))}>
          <FormField
            control={form.control}
            name='code'
            render={({ field }) => (
              <FormItem>
                <FormLabel className='sr-only'>
                  {t('Invitation Code')}
                </FormLabel>
                <div className='flex items-center gap-2'>
                  <FormControl>
                    <Input
                      {...field}
                      autoComplete='off'
                      placeholder={t('Enter invitation code')}
                      disabled={apply.isPending}
                    />
                  </FormControl>
                  <Button
                    type='submit'
                    disabled={apply.isPending || !field.value.trim()}
                  >
                    {t('Apply')}
                  </Button>
                </div>
                <FormMessage role='alert' />
              </FormItem>
            )}
          />
        </form>
      </Form>
      <ConfirmDialog
        open={!!pendingCode}
        onOpenChange={(open) => {
          if (!open && !apply.isPending) setPendingCode('')
        }}
        title={t('Apply invitation code?')}
        desc={t(
          'This will change your account group and may affect model access and pricing.'
        )}
        handleConfirm={() => apply.mutate(pendingCode)}
        isLoading={apply.isPending}
      />
    </TitledCard>
  )
}
