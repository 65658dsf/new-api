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
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { type MailSettings, monitorQueryKey, saveMailSettings } from '../api'
import { type MailForm, mailSchema } from '../lib/schema'

export function MailDialog({
  settings,
  onClose,
}: {
  settings: MailSettings | undefined
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const form = useForm<MailForm>({
    resolver: zodResolver(mailSchema(t, settings?.client_id)),
    defaultValues: {
      email: settings?.email ?? '',
      client_id: settings?.client_id ?? '',
      client_secret: '',
    },
  })
  const { isSubmitting, errors } = form.formState
  async function onSubmit(values: MailForm) {
    try {
      await saveMailSettings(values)
      toast.success(t('Saved successfully'))
      void client.invalidateQueries({ queryKey: monitorQueryKey })
      onClose()
    } catch (error) {
      markServerErrorHandled(error)
      form.setError('root', { message: getServerErrorMessage(error) })
    }
  }
  const fields = [
    ['email', t('Admin email')],
    ['client_id', t('Client ID')],
    ['client_secret', t('Client Secret')],
  ] as const
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !isSubmitting) onClose()
      }}
      title={t('XZNOAuth email alerts (email.send)')}
      description={t(
        'Saving applies these email settings to all existing and future accounts.'
      )}
      contentClassName='sm:max-w-lg'
      footer={
        <>
          <Button variant='outline' disabled={isSubmitting} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button type='submit' form='balance-mail' disabled={isSubmitting}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id='balance-mail'
          noValidate
          className='grid gap-4'
          onSubmit={form.handleSubmit(onSubmit)}
        >
          {fields.map(([name, label]) => (
            <FormField
              key={name}
              name={name}
              control={form.control}
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{label}</FormLabel>
                  <FormControl>
                    {name === 'client_secret' ? (
                      <PasswordInput
                        {...field}
                        autoComplete='new-password'
                        placeholder={
                          settings?.client_id
                            ? t('Leave blank to keep the current value')
                            : undefined
                        }
                      />
                    ) : (
                      <Input
                        {...field}
                        type={name === 'email' ? 'email' : 'text'}
                        autoComplete='off'
                      />
                    )}
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          ))}
          {errors.root && (
            <p className='text-destructive text-sm' role='alert'>
              {errors.root.message}
            </p>
          )}
        </form>
      </Form>
    </Dialog>
  )
}
