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
import { useQueryClient } from '@tanstack/react-query'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { MultiSelect } from '@/components/multi-select'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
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
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Switch } from '@/components/ui/switch'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  type LocalChannel,
  type Monitor,
  monitorQueryKey,
  saveMonitor,
} from '../api'
import { type MonitorForm, monitorSchema } from '../lib/schema'

export function AccountDialog({
  account,
  channels,
  onRetry,
  canOperate,
  onClose,
}: {
  account?: Monitor
  channels?: LocalChannel[]
  onRetry?: () => void
  canOperate: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const form = useForm<MonitorForm>({
    resolver: zodResolver(monitorSchema(t, account)),
    defaultValues: {
      provider: account?.provider ?? 'newapi',
      name: account?.name ?? '',
      base_url: account?.base_url ?? '',
      token: '',
      threshold: account?.threshold ?? 10,
      interval_seconds: account?.interval_seconds ?? 300,
      enabled: account?.enabled ?? true,
      channel_ids: account?.channel_ids ?? [],
    },
  })
  const { isSubmitting, errors } = form.formState
  const provider = useWatch({ control: form.control, name: 'provider' })
  const sub2 = provider === 'sub2api'
  async function onSubmit(values: MonitorForm) {
    try {
      await saveMonitor(values, account?.id)
      toast.success(t('Saved successfully'))
      void client.invalidateQueries({ queryKey: monitorQueryKey })
      onClose()
    } catch (error) {
      markServerErrorHandled(error)
      form.setError('root', { message: getServerErrorMessage(error) })
    }
  }
  const fields = [
    ['name', t('Name'), 'text'],
    ['base_url', t('API Base URL'), 'url'],
    ['token', sub2 ? t('Sub2API key') : t('Upstream API key'), 'password'],
    ['threshold', t('Alert threshold (USD)'), 'number'],
    ['interval_seconds', t('Check interval (60–86400 seconds)'), 'number'],
  ] as const
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !isSubmitting) onClose()
      }}
      title={account ? t('Edit account') : t('Add account')}
      description={
        sub2
          ? t('Enter the site URL and a wallet API key without a quota limit.')
          : t('Enable user quota queries on the upstream API key.')
      }
      contentClassName='sm:max-w-2xl'
      footer={
        <>
          <Button variant='outline' disabled={isSubmitting} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button type='submit' form='balance-monitor' disabled={isSubmitting}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id='balance-monitor'
          noValidate
          className='grid gap-4 sm:grid-cols-2'
          onSubmit={form.handleSubmit(onSubmit)}
        >
          <FormField
            control={form.control}
            name='provider'
            render={({ field }) => (
              <FormItem className='sm:col-span-2'>
                <FormLabel>{t('Platform')}</FormLabel>
                <FormControl>
                  <RadioGroup
                    aria-label={t('Platform')}
                    className='flex gap-6'
                    value={field.value}
                    onValueChange={(v) => {
                      field.onChange(v)
                      form.setValue('token', '')
                    }}
                  >
                    {(['newapi', 'sub2api'] as const).map((value) => (
                      <div key={value} className='flex items-center gap-2'>
                        <RadioGroupItem id={`balance-${value}`} value={value} />
                        <Label
                          htmlFor={`balance-${value}`}
                          className='cursor-pointer'
                        >
                          {value === 'newapi' ? t('New API') : 'Sub2API'}
                        </Label>
                      </div>
                    ))}
                  </RadioGroup>
                </FormControl>
              </FormItem>
            )}
          />
          {fields.map(([name, label, type]) => (
            <FormField
              control={form.control}
              key={name}
              name={name}
              render={({ field }) => (
                <FormItem
                  className={name === 'token' ? 'sm:col-span-2' : undefined}
                >
                  <FormLabel>{label}</FormLabel>
                  <FormControl>
                    {type === 'password' ? (
                      <PasswordInput
                        {...field}
                        autoComplete='new-password'
                        placeholder={
                          account?.provider === provider
                            ? t('Leave blank to keep the current value')
                            : undefined
                        }
                      />
                    ) : (
                      <Input
                        {...field}
                        type={type}
                        autoComplete='off'
                        placeholder={
                          name === 'base_url'
                            ? 'https://api.example.com'
                            : undefined
                        }
                        value={Number.isNaN(field.value) ? '' : field.value}
                        onChange={(event) =>
                          field.onChange(
                            type === 'number'
                              ? event.target.valueAsNumber
                              : event.target.value
                          )
                        }
                        {...(type === 'number' && {
                          min: name === 'threshold' ? 0 : 60,
                          step: name === 'threshold' ? 'any' : 1,
                          max: name === 'threshold' ? undefined : 86400,
                        })}
                      />
                    )}
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          ))}
          {canOperate && (
            <FormField
              control={form.control}
              name='channel_ids'
              render={({ field }) => (
                <FormItem className='min-w-0 sm:col-span-2'>
                  <FormLabel>
                    {t('Linked channels')} · {t('Optional')}
                  </FormLabel>
                  <FormControl>
                    <MultiSelect
                      options={(channels ?? []).map((channel) => ({
                        label: `#${channel.id} ${channel.name}`,
                        value: String(channel.id),
                      }))}
                      selected={field.value.map(String)}
                      onChange={(values) => field.onChange(values.map(Number))}
                      placeholder={
                        channels ? t('Linked channels') : t('Loading...')
                      }
                      emptyText={t('No channels found')}
                      disabled={!channels || isSubmitting}
                      maxVisibleChips={5}
                    />
                  </FormControl>
                  {onRetry && <ErrorState onRetry={onRetry} />}
                  <FormDescription>
                    {t(
                      'Below the threshold, disable linked channels with backups. Keep the last channel for each group and model online and email the admin. Above the threshold, restore only channels disabled by this monitor.'
                    )}
                  </FormDescription>
                  {!!account?.disabled_ids?.length && (
                    <p className='text-warning text-sm'>
                      {t(
                        'Unlinking or deleting the account leaves disabled channels off.'
                      )}
                    </p>
                  )}
                  <FormMessage />
                </FormItem>
              )}
            />
          )}
          <FormField
            control={form.control}
            name='enabled'
            render={({ field }) => (
              <FormItem className='flex items-center justify-between sm:col-span-2'>
                <FormLabel>{t('Automatic checks')}</FormLabel>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </FormItem>
            )}
          />
          {errors.root && (
            <p className='text-destructive text-sm sm:col-span-2' role='alert'>
              {errors.root.message}
            </p>
          )}
        </form>
      </Form>
    </Dialog>
  )
}
