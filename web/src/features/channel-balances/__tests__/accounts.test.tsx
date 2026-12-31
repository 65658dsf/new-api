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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { Monitor } from '../api'
import { ChannelBalances } from '../index'

const originalAuth = useAuthStore.getState().auth
const account: Monitor = {
  channel_ids: null,
  protected_ids: null,
  disabled_ids: null,
  id: 7,
  provider: 'newapi',
  name: 'Relay',
  base_url: 'https://upstream.example',
  threshold: 5000,
  interval_seconds: 60,
  enabled: true,
  email: 'admin@example.com',
  client_id: 'app',
  balance: 3237.5,
  query_error: '',
  mail_status: '',
  mail_at: 0,
  busy_until: 0,
  next_check: 0,
  checked_at: 1234,
}
const path = '/api/channel/balance-monitors'
let client: QueryClient
let accounts: Monitor[]

function openPage() {
  render(
    <QueryClientProvider client={client}>
      <ChannelBalances />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  accounts = [account]
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === path) return { data: { success: true, data: accounts } }
    if (url === `${path}/channels`) {
      return {
        data: {
          success: true,
          data: [
            { id: 1, name: 'North' },
            { id: 2, name: 'South' },
          ],
        },
      }
    }
    return {
      data: {
        success: true,
        data: { email: account.email, client_id: account.client_id },
      },
    }
  })
})
afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.setState({ auth: originalAuth })
})

test('editing an account allows linking two local channels by name', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  openPage()
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const picker = await screen.findByRole('combobox', {
    name: 'Linked channels',
  })
  await waitFor(() => expect(picker).toBeEnabled())
  await user.click(picker)
  await user.click(await screen.findByRole('option', { name: /North/ }))
  await user.click(await screen.findByRole('option', { name: /South/ }))
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      `${path}/7`,
      expect.objectContaining({ channel_ids: [1, 2] })
    )
  )
})

test('the account distinguishes a stopped channel from the remaining route and allows unlinking', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  accounts = [
    { ...account, channel_ids: [1, 2], disabled_ids: [1], protected_ids: [2] },
  ]
  openPage()
  expect(await screen.findByText(/Disabled by balance monitor/)).toBeVisible()
  expect(await screen.findByText(/Kept online without a backup/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  const picker = await screen.findByRole('combobox', {
    name: 'Linked channels',
  })
  await user.click(picker)
  await user.click(await screen.findByRole('option', { name: /North/ }))
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      `${path}/7`,
      expect.objectContaining({ channel_ids: [2] })
    )
  )
})

test('a channel already linked to another account is unavailable when creating an account', async () => {
  accounts = [{ ...account, channel_ids: [1] }]
  const user = userEvent.setup()
  openPage()
  await screen.findByText('Relay')
  await user.click(screen.getByRole('button', { name: 'Add account' }))
  await user.click(
    await screen.findByRole('combobox', { name: 'Linked channels' })
  )
  expect(await screen.findByRole('option', { name: /South/ })).toBeVisible()
  expect(screen.queryByRole('option', { name: /North/ })).toBeNull()
})

test('checking an account and testing delivery call independent endpoints and report delivery failures', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: { success: true, data: { account, status: 'OAUTH_HTTP_403' } },
    })
    .mockResolvedValueOnce({
      data: { success: true, data: { account, status: 'accepted' } },
    })
  const success = vi.spyOn(toast, 'success')
  const failure = vi.spyOn(toast, 'error')
  openPage()
  await user.click(await screen.findByRole('button', { name: 'Check now' }))
  await waitFor(() =>
    expect(failure).toHaveBeenCalledWith('Operation failed', {
      description: 'OAUTH_HTTP_403',
    })
  )
  expect(success).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Send test email' }))
  await waitFor(() =>
    expect(success).toHaveBeenCalledWith('Email accepted by provider')
  )
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    `${path}/7/check`,
    `${path}/7/test-email`,
  ])
})

test('editing keeps credentials private and changing the destination requires a fresh token', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  openPage()
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const token = await screen.findByLabelText('Upstream API key')
  expect(token).toHaveValue('')
  expect(screen.queryByLabelText('Client Secret')).toBeNull()
  expect(screen.queryByLabelText('Admin email')).toBeNull()
  const address = screen.getByDisplayValue(account.base_url)
  await user.clear(address)
  await user.type(address, 'https://other.example')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('This field is required')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.type(token, 'sk-example')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      `${path}/7`,
      expect.objectContaining({
        base_url: 'https://other.example',
        token: 'sk-example',
        interval_seconds: 60,
        threshold: 5000,
      })
    )
  )
})

test('the shared sender retains its secret only for the same client', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  openPage()
  await screen.findByText(account.name)
  await user.click(screen.getByRole('button', { name: 'Email settings' }))
  const secret = await screen.findByLabelText('Client Secret')
  expect(secret).toHaveValue('')
  const id = screen.getByLabelText('Client ID')
  await user.type(id, '2')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('This field is required')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.clear(id)
  await user.type(id, account.client_id)
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(`${path}/mail`, {
      email: account.email,
      client_id: account.client_id,
      client_secret: '',
    })
  )
})

test('a Sub2API account only submits upstream and monitoring fields', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  openPage()
  await user.click(await screen.findByRole('button', { name: 'Add account' }))
  await user.click(await screen.findByRole('radio', { name: 'Sub2API' }))
  await user.type(await screen.findByLabelText('Name'), 'Second')
  await user.type(
    screen.getByLabelText('API Base URL'),
    'https://second.example'
  )
  await user.type(screen.getByLabelText('Sub2API key'), 'sk-second')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(path, {
      channel_ids: [],
      provider: 'sub2api',
      name: 'Second',
      base_url: 'https://second.example',
      token: 'sk-second',
      threshold: 10,
      interval_seconds: 300,
      enabled: true,
    })
  )
})

test('read-only admins see stale balance warnings without action buttons', async () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 2,
        username: 'observer',
        role: ROLE.ADMIN,
        permissions: { admin_permissions: { channel: { read: true } } },
      },
    },
  })
  vi.mocked(api.get).mockResolvedValue({
    data: {
      success: true,
      data: [{ ...account, query_error: 'USER_QUOTA_MISSING' }],
    },
  })
  openPage()
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Showing the last known balance.'
  )
  expect(screen.queryByRole('button', { name: 'Check now' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add account' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Email settings' })).toBeNull()
})
