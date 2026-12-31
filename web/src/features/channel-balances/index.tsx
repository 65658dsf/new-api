import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Mail, Pencil, Plus, RefreshCw, Trash2, Wallet } from 'lucide-react'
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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { formatCurrencyFromUSD } from '@/lib/currency'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  getMailSettings,
  type MailSettings,
  mailQueryKey,
  listMonitors,
  listLocalChannels,
  type Monitor,
  monitorQueryKey,
  runMonitor,
} from './api'
import { AccountDialog } from './components/account-dialog'
import { MailDialog } from './components/mail-dialog'

export function ChannelBalances() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canManage = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
  )
  const canOperate = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.OPERATE
  )
  const [editing, setEditing] = useState<Monitor | null>()
  const [showMail, setShowMail] = useState(false)
  const mail = useQuery({
    queryKey: mailQueryKey,
    queryFn: getMailSettings,
    retry: false,
    refetchInterval: 30000,
  })
  const accounts = useQuery({
    queryKey: monitorQueryKey,
    queryFn: listMonitors,
    refetchInterval: 10000,
    retry: false,
  })
  const channels = useQuery({
    queryKey: [...monitorQueryKey, 'channels'],
    queryFn: listLocalChannels,
    enabled:
      editing !== undefined ||
      !!accounts.data?.some((account) => account.channel_ids?.length),
    retry: false,
  })
  const channelNames = new Map(
    channels.data?.map((channel) => [channel.id, channel.name])
  )
  const taken = new Set(
    accounts.data?.flatMap((row) =>
      row.id === editing?.id ? [] : (row.channel_ids ?? [])
    )
  )
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Channel balances')}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        {canManage && (
          <div className='flex flex-wrap gap-2'>
            <Button
              variant='outline'
              disabled={mail.isPending}
              onClick={() => setShowMail(true)}
            >
              <Mail />
              {t('Email settings')}
            </Button>
            <Button onClick={() => setEditing(null)}>
              <Plus />
              {t('Add account')}
            </Button>
          </div>
        )}
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <p className='text-muted-foreground mb-5 text-sm'>
          {t(
            'Without linked channels, checks email the admin once at or below the threshold. Alerts reset after recovery.'
          )}
        </p>
        {mail.isError && (
          <ErrorState
            title={t('Operation failed')}
            onRetry={() => void mail.refetch()}
          />
        )}
        {mail.data && !mail.data.client_id && (
          <p className='text-warning mb-4 text-sm'>
            {t(
              'Set up email once for all accounts. Existing individual settings stay active until then.'
            )}
          </p>
        )}
        {showMail && canManage && (
          <MailDialog settings={mail.data} onClose={() => setShowMail(false)} />
        )}
        {accounts.isPending && <LoadingState />}
        {accounts.isError && (
          <ErrorState onRetry={() => void accounts.refetch()} />
        )}
        {accounts.data?.length === 0 && (
          <EmptyState
            bordered
            icon={Wallet}
            title={t('No monitored accounts')}
          />
        )}
        {accounts.data && accounts.data.length > 0 && (
          <div className='grid gap-4 lg:grid-cols-2 2xl:grid-cols-3'>
            {accounts.data.map((account) => (
              <AccountCard
                key={account.id}
                account={account}
                channelNames={channelNames}
                sender={mail.data}
                checking={account.busy_until * 1000 > accounts.dataUpdatedAt}
                onEdit={
                  canManage && (canOperate || !account.channel_ids?.length)
                    ? () => setEditing(account)
                    : undefined
                }
              />
            ))}
          </div>
        )}
        {editing !== undefined && canManage && (
          <AccountDialog
            account={editing ?? undefined}
            channels={channels.data?.filter(
              (channel) => !taken.has(channel.id)
            )}
            onRetry={
              channels.isError ? () => void channels.refetch() : undefined
            }
            canOperate={canOperate}
            onClose={() => setEditing(undefined)}
          />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function AccountCard({
  account,
  channelNames,
  checking,
  sender,
  onEdit,
}: {
  account: Monitor
  channelNames: Map<number, string>
  sender: MailSettings | undefined
  checking: boolean
  onEdit?: (() => void) | undefined
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const currency = { locale, digitsLarge: 2, digitsSmall: 4, abbreviate: false }
  const client = useQueryClient()
  const [deleting, setDeleting] = useState(false)
  const mutation = useMutation({
    mutationFn: runMonitor,
    retry: false,
    onSuccess: (result, { action }) => {
      if (action === 'delete') {
        setDeleting(false)
        toast.success(t('Deleted successfully'))
        return
      }
      const status = result?.status
      if (
        status === 'normal' &&
        result?.account.balance === result?.account.threshold
      ) {
        toast.info(t('No changes'))
      } else if (status === 'normal') {
        toast.success(t('Balance above threshold'))
      } else if (status === 'channels_disabled') {
        toast.success(t('Disabled by balance monitor'))
      } else if (status === 'accepted') {
        toast.success(t('Email accepted by provider'))
      } else if (
        status === 'suppressed' &&
        result?.account.mail_status === 'accepted'
      ) {
        toast.info(t('Alert already accepted'))
      } else if (status === 'unknown' || status === 'suppressed') {
        toast.warning(t('Delivery uncertain. Automatic retries paused.'))
      } else if (status === 'USER_QUOTA_MISSING') {
        toast.error(t('Enable user quota queries on the upstream API key.'))
      } else if (status === 'SUB2API_WALLET_MISSING') {
        toast.error(
          t(
            'Sub2API did not return a wallet balance. Use a wallet API key without a quota limit.'
          )
        )
      } else if (status === 'MAIL_NOT_CONFIGURED') {
        toast.warning(
          t(
            'Set up email once for all accounts. Existing individual settings stay active until then.'
          )
        )
      } else toast.error(t('Operation failed'), { description: status })
    },
    onError: (error) => handleServerError(error),
    onSettled: () => client.invalidateQueries({ queryKey: monitorQueryKey }),
  })
  const { id, balance, threshold, query_error: problem } = account
  const recipient = sender?.email || account.email
  const destinationChanged =
    sender?.client_id &&
    (sender.client_id !== account.client_id || sender.email !== account.email)
  const mail = destinationChanged ? '' : account.mail_status
  const low =
    balance !== null &&
    (balance < threshold ||
      (!account.channel_ids?.length && balance === threshold))
  const busy = mutation.isPending || checking
  let lastMail = mail
  if (mail === 'MAIL_NOT_CONFIGURED') lastMail = t('Not configured')
  if (mail === 'accepted') lastMail = t('Email accepted by provider')
  if (mail === 'unknown') {
    lastMail = t('Delivery uncertain. Automatic retries paused.')
  }
  let errorMessage = problem
  if (problem === 'CHANNEL_UPDATE_FAILED') {
    errorMessage = t('Could not update linked channels.')
  }
  if (problem === 'SUB2API_WALLET_MISSING') {
    errorMessage = t(
      'Sub2API did not return a wallet balance. Use a wallet API key without a quota limit.'
    )
  }
  if (problem === 'USER_QUOTA_MISSING') {
    errorMessage = t('Enable user quota queries on the upstream API key.')
  }
  if (problem === 'CREDENTIALS_UNAVAILABLE') {
    errorMessage = t(
      'Configure a persistent CRYPTO_SECRET or SESSION_SECRET and re-enter both secrets'
    )
  }
  return (
    <Card className='min-w-0'>
      <CardContent className='flex h-full flex-col gap-4'>
        <div className='flex items-start justify-between gap-3'>
          <div className='min-w-0'>
            <h2 className='truncate font-semibold' title={account.name}>
              {account.name}
            </h2>
            <p
              className='text-muted-foreground truncate text-xs'
              title={account.base_url}
            >
              {account.provider === 'sub2api' ? 'Sub2API' : t('New API')} ·{' '}
              {account.base_url}
            </p>
          </div>
          <StatusBadge
            variant={account.enabled ? 'success' : 'neutral'}
            label={account.enabled ? t('Automatic checks') : t('Disabled')}
          />
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <span className='text-2xl font-semibold tabular-nums'>
            {formatCurrencyFromUSD(balance, currency)}
          </span>
          {problem ? (
            <StatusBadge variant='warning' label={t('Check failed')} />
          ) : (
            low && <StatusBadge variant='warning' label={t('Low balance')} />
          )}
        </div>
        <dl className='[&_dt]:text-muted-foreground grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-2 text-sm [&_dd]:text-end [&_dd]:wrap-anywhere'>
          <dt>{t('Alert threshold')}</dt>
          <dd>{formatCurrencyFromUSD(threshold, currency)}</dd>
          {!!account.channel_ids?.length && (
            <>
              <dt>{t('Linked channels')}</dt>
              <dd>
                {account.channel_ids.map((channelId) => (
                  <div key={channelId}>
                    #{channelId} {channelNames.get(channelId)}
                    {account.disabled_ids?.includes(channelId) && (
                      <span className='text-destructive'>
                        {' '}
                        · {t('Disabled by balance monitor')}
                      </span>
                    )}
                    {account.protected_ids?.includes(channelId) && (
                      <span className='text-warning'>
                        {' '}
                        · {t('Kept online without a backup')}
                      </span>
                    )}
                  </div>
                ))}
              </dd>
            </>
          )}
          <dt>{t('Admin email')}</dt>
          <dd>{recipient || t('Not configured')}</dd>
          <dt>{t('Last check')}</dt>
          <dd>
            {account.checked_at
              ? formatTimestampToDate(account.checked_at)
              : t('Not checked')}
          </dd>
          {account.enabled && (
            <>
              <dt>{t('Next check')}</dt>
              <dd>
                {formatTimestampToDate(account.next_check)} ·{' '}
                {formatNumber(account.interval_seconds, locale)} {t('seconds')}
              </dd>
            </>
          )}
          {mail && (
            <>
              <dt>{t('Email alert')}</dt>
              <dd
                className={
                  mail === 'accepted' ? 'text-success' : 'text-destructive'
                }
              >
                {lastMail}
                <br />
                {formatTimestampToDate(account.mail_at)}
              </dd>
            </>
          )}
        </dl>
        {problem && (
          <p className='text-destructive text-sm wrap-anywhere' role='alert'>
            {errorMessage}
            {balance !== null && ` ${t('Showing the last known balance.')}`}
          </p>
        )}
        {onEdit && (
          <div className='mt-auto flex flex-wrap items-center gap-2 border-t pt-4'>
            <Button
              size='sm'
              disabled={busy}
              onClick={() => mutation.mutate({ id, action: 'check' })}
            >
              <RefreshCw className={busy ? 'animate-spin' : undefined} />
              {t('Check now')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={busy || !recipient}
              onClick={() => mutation.mutate({ id, action: 'test-email' })}
            >
              <Mail />
              {t('Send test email')}
            </Button>
            <Button
              size='icon-sm'
              variant='ghost'
              className='ms-auto'
              aria-label={t('Edit')}
              disabled={busy}
              onClick={onEdit}
            >
              <Pencil />
            </Button>
            <Button
              size='icon-sm'
              variant='ghost'
              aria-label={t('Delete')}
              disabled={busy}
              onClick={() => setDeleting(true)}
            >
              <Trash2 />
            </Button>
            <ConfirmDialog
              open={deleting}
              onOpenChange={setDeleting}
              title={t('Delete Account')}
              desc={[
                t(
                  'Stop monitoring {{name}} and delete its saved credentials?',
                  { name: account.name }
                ),
                account.disabled_ids?.length
                  ? t(
                      'Unlinking or deleting the account leaves disabled channels off.'
                    )
                  : '',
              ]
                .join(' ')
                .trim()}
              confirmText={t('Delete')}
              destructive
              isLoading={mutation.isPending}
              handleConfirm={() => mutation.mutate({ id, action: 'delete' })}
            />
          </div>
        )}
      </CardContent>
    </Card>
  )
}
