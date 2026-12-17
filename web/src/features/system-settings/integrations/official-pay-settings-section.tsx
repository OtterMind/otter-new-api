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
import { useForm, type Resolver } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Alert, AlertDescription } from '@/components/ui/alert'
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
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import {
  buildOfficialPayUpdates,
  officialPaySettingsSchema,
  type OfficialPaySettingsValues,
} from './official-pay-options'

interface OfficialPaySettingsSectionProps {
  defaultValues: OfficialPaySettingsValues
}

export function OfficialPaySettingsSection(
  props: OfficialPaySettingsSectionProps
) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()

  const form = useForm<OfficialPaySettingsValues>({
    resolver: zodResolver(
      officialPaySettingsSchema
    ) as unknown as Resolver<OfficialPaySettingsValues>,
    defaultValues: props.defaultValues,
  })

  const { isDirty, isSubmitting } = form.formState
  const saving = updateOption.isPending || isSubmitting

  async function onSubmit(values: OfficialPaySettingsValues) {
    const updates = buildOfficialPayUpdates(values, props.defaultValues)
    if (updates.length === 0) {
      toast.info(t('No changes to save'))
      return
    }
    for (const update of updates) {
      await updateOption.mutateAsync(update)
    }
    form.reset({
      ...values,
      WechatPayMchPrivateKey: '',
      WechatPayAPIv3Secret: '',
      AlipayAppPrivateKey: '',
    })
  }

  const textField = (
    name: keyof OfficialPaySettingsValues,
    label: string,
    description?: string
  ) => (
    <FormField
      control={form.control}
      name={name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{label}</FormLabel>
          <FormControl>
            <Input
              autoComplete='off'
              spellCheck={false}
              value={field.value as string}
              onChange={field.onChange}
              onBlur={field.onBlur}
              name={field.name}
              ref={field.ref}
            />
          </FormControl>
          {description && <FormDescription>{description}</FormDescription>}
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const keyField = (
    name: keyof OfficialPaySettingsValues,
    label: string,
    description: string,
    placeholder: string
  ) => (
    <FormField
      control={form.control}
      name={name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{label}</FormLabel>
          <FormControl>
            <Textarea
              rows={4}
              placeholder={placeholder}
              autoComplete='off'
              spellCheck={false}
              className='font-mono text-xs break-all'
              value={field.value as string}
              onChange={field.onChange}
              onBlur={field.onBlur}
              name={field.name}
              ref={field.ref}
            />
          </FormControl>
          <FormDescription>{description}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const switchField = (
    name: 'WechatPayEnabled' | 'AlipayEnabled' | 'AlipaySandbox',
    label: string,
    description: string
  ) => (
    <FormField
      control={form.control}
      name={name}
      render={({ field }) => (
        <SettingsSwitchItem>
          <SettingsSwitchContent>
            <FormLabel>{label}</FormLabel>
            <FormDescription>{description}</FormDescription>
          </SettingsSwitchContent>
          <FormControl>
            <Switch
              checked={field.value}
              onCheckedChange={field.onChange}
              disabled={saving}
            />
          </FormControl>
        </SettingsSwitchItem>
      )}
    />
  )

  return (
    <SettingsSection title={t('WeChat Pay & Alipay')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={saving}
            isSaveDisabled={!isDirty}
            saveLabel='Save WeChat Pay & Alipay settings'
          />
          <Alert>
            <AlertDescription className='text-xs'>
              {t(
                'Direct merchant integration with QR code payment. The top-up price and minimum amount follow the Epay settings, and the notification URL is set on each order from the callback address.'
              )}
            </AlertDescription>
          </Alert>

          <div className='space-y-4'>
            <h3 className='text-base font-medium'>{t('WeChat Pay')}</h3>
            {switchField(
              'WechatPayEnabled',
              t('Enable WeChat Pay'),
              t('API v3 Native payment: users scan a QR code with WeChat')
            )}
            <div className='grid gap-6 md:grid-cols-2'>
              {textField('WechatPayAppID', t('AppID'))}
              {textField('WechatPayMchID', t('Merchant ID'))}
              {textField(
                'WechatPayMchSerialNo',
                t('Merchant certificate serial number')
              )}
              <FormField
                control={form.control}
                name='WechatPayAPIv3Secret'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('APIv3 key')}</FormLabel>
                    <FormControl>
                      <Input
                        type='password'
                        autoComplete='new-password'
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t('Leave blank to keep the existing key')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>
            {keyField(
              'WechatPayMchPrivateKey',
              t('Merchant private key'),
              t(
                'Contents of apiclient_key.pem. Leave blank to keep the existing key'
              ),
              '-----BEGIN PRIVATE KEY-----'
            )}
          </div>

          <div className='space-y-4'>
            <h3 className='text-base font-medium'>{t('Alipay')}</h3>
            {switchField(
              'AlipayEnabled',
              t('Enable Alipay'),
              t(
                'Face-to-face precreate payment: users scan a QR code with Alipay'
              )
            )}
            {switchField(
              'AlipaySandbox',
              t('Sandbox mode'),
              t('Use the Alipay sandbox gateway for testing')
            )}
            {textField('AlipayAppID', t('AppID'))}
            <div className='grid gap-6 md:grid-cols-2 md:items-start'>
              {keyField(
                'AlipayAppPrivateKey',
                t('Application private key'),
                t('Leave blank to keep the existing key'),
                'MIIEvQIBADANBgkqhkiG9w0BAQEFAASC...'
              )}
              {keyField(
                'AlipayPublicKey',
                t('Alipay public key'),
                t('The Alipay public key, not the application public key'),
                'MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A...'
              )}
            </div>
          </div>
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
