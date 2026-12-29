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
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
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
import { Switch } from '@/components/ui/switch'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { type Monitor, monitorQueryKey, saveMonitor } from '../api'
import { type MonitorForm, monitorSchema } from '../lib/schema'

export function AccountDialog({
  account,
  onClose,
}: {
  account?: Monitor
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const form = useForm<MonitorForm>({
    resolver: zodResolver(monitorSchema(t, account)),
    defaultValues: {
      name: account?.name ?? '',
      base_url: account?.base_url ?? '',
      token: '',
      threshold: account?.threshold ?? 10,
      interval_seconds: account?.interval_seconds ?? 300,
      email: account?.email ?? '',
      client_id: account?.client_id ?? '',
      client_secret: '',
      enabled: account?.enabled ?? true,
    },
  })
  const { isSubmitting, errors } = form.formState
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
    ['token', t('Upstream API key'), 'password'],
    ['threshold', t('Alert threshold (USD)'), 'number'],
    ['interval_seconds', t('Check interval (60–86400 seconds)'), 'number'],
    ['email', t('Admin email'), 'email'],
    ['client_id', t('Client ID'), 'text'],
    ['client_secret', t('Client Secret'), 'password'],
  ] as const
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !isSubmitting) onClose()
      }}
      title={account ? t('Edit account') : t('Add account')}
      description={t('Enable user quota queries on the upstream API key.')}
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
          {fields.map(([name, label, type]) => (
            <FormField
              control={form.control}
              key={name}
              name={name}
              render={({ field }) => (
                <FormItem
                  className={
                    name === 'token' || name === 'email'
                      ? 'sm:col-span-2'
                      : undefined
                  }
                >
                  {name === 'email' && (
                    <h3 className='mt-1 border-t pt-4 text-sm font-semibold'>
                      {t('XZNOAuth email alerts (email.send)')}
                    </h3>
                  )}
                  <FormLabel>{label}</FormLabel>
                  <FormControl>
                    {type === 'password' ? (
                      <PasswordInput
                        {...field}
                        autoComplete='new-password'
                        placeholder={
                          account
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
