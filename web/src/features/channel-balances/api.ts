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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { MailForm, MonitorForm } from './lib/schema'

export type Monitor = Omit<MonitorForm, 'token' | 'channel_ids'> & {
  channel_ids: number[] | null
  disabled_ids: number[] | null
  protected_ids: number[] | null
  email: string
  client_id: string
  id: number
  balance: number | null
  checked_at: number
  query_error: string
  mail_status: string
  mail_at: number
  next_check: number
  busy_until: number
}

export type MonitorAction = 'check' | 'test-email' | 'delete'
const endpoint = '/api/channel/balance-monitors'
export const monitorQueryKey = ['channel-balances'] as const
export type LocalChannel = { id: number; name: string }
export async function listLocalChannels({ signal }: { signal: AbortSignal }) {
  const response = await api.get<{ success: boolean; data: LocalChannel[] }>(
    `${endpoint}/channels`,
    { signal }
  )
  return requireServerSuccess(response.data).data
}

export type MailSettings = Omit<MailForm, 'client_secret'>
export const mailQueryKey = [...monitorQueryKey, 'mail'] as const
export async function getMailSettings({ signal }: { signal: AbortSignal }) {
  const response = await api.get<{ success: boolean; data: MailSettings }>(
    `${endpoint}/mail`,
    { signal }
  )
  return requireServerSuccess(response.data).data
}
export async function saveMailSettings(values: MailForm) {
  const response = await api.post(`${endpoint}/mail`, values)
  requireServerSuccess(response.data)
}

export async function listMonitors({ signal }: { signal: AbortSignal }) {
  const response = await api.get<{ success: boolean; data: Monitor[] }>(
    endpoint,
    { signal }
  )
  return requireServerSuccess(response.data).data
}

export async function saveMonitor(values: MonitorForm, id?: number) {
  const response = await api.post(id ? `${endpoint}/${id}` : endpoint, values)
  requireServerSuccess(response.data)
}

export async function runMonitor({
  id,
  action,
}: {
  id: number
  action: MonitorAction
}) {
  const response = await api.post<{
    success: boolean
    data: { account: Monitor; status: string } | null
  }>(`${endpoint}/${id}/${action}`, {}, { timeout: 55000 })
  return requireServerSuccess(response.data).data
}
