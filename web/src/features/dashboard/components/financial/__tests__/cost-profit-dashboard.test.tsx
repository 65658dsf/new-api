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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'

import { CostProfitDashboard } from '../cost-profit-dashboard'

vi.mock('@/context/theme-customization-provider', () => ({
  useThemeCustomization: () => ({ customization: { preset: 'default' } }),
}))
vi.mock('@/lib/use-chart-theme', () => ({
  useChartTheme: () => ({ resolvedTheme: 'light', themeReady: true }),
}))
vi.mock('@visactor/react-vchart', () => ({
  VChart: (props: {
    spec: { data: { values: { metric: string; value: number }[] }[] }
  }) => (
    <div role='img' aria-label='Trend'>
      {props.spec.data[0].values.map((point) => (
        <span key={point.metric}>
          {point.metric} {point.value}
        </span>
      ))}
    </div>
  ),
}))

afterEach(() => {
  vi.restoreAllMocks()
})

function renderDashboard(withCompensation: boolean) {
  const values = {
    revenue_usd: 12,
    cost_usd: 10,
    ...(withCompensation && { compensation_usd: 5 }),
    profit_usd: withCompensation ? -3 : 2,
    request_count: 4,
    covered_count: 4,
    uncovered_count: 0,
  }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        summary: { ...values, profit_margin: values.profit_usd / 12 },
        trend: [{ ...values, date: '2026-01-03' }],
        by_channel: [{ ...values, id: 9, name: 'west' }],
        by_model: [{ ...values, name: 'image' }],
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <CostProfitDashboard />
    </QueryClientProvider>
  )
}

it('shows the reported loss and compensation once across the summary, trend and both breakdowns', async () => {
  const user = userEvent.setup()
  renderDashboard(true)
  await screen.findByText('west')
  expect(screen.getAllByText(formatBillingCurrencyFromUSD(5))).toHaveLength(2)
  expect(screen.getAllByText(formatBillingCurrencyFromUSD(-3))).toHaveLength(2)
  expect(screen.getByText('-25%')).toBeInTheDocument()
  const trend = within(screen.getByRole('img', { name: 'Trend' }))
  expect(trend.getByText('Compensation 5')).toBeInTheDocument()
  expect(trend.getByText('Profit -3')).toBeInTheDocument()
  await user.click(screen.getByText('Models'))
  const row = within(screen.getByRole('row', { name: /image/ }))
  expect(row.getByText(formatBillingCurrencyFromUSD(5))).toBeInTheDocument()
  expect(row.getByText(formatBillingCurrencyFromUSD(-3))).toBeInTheDocument()
  expect(row.getByText('100%')).toBeInTheDocument()
})

it('does not invent compensation when an older report omits it', async () => {
  renderDashboard(false)
  await screen.findByText('west')
  expect(screen.getAllByText(formatBillingCurrencyFromUSD(2))).toHaveLength(2)
  expect(screen.queryByText('Compensation')).not.toBeInTheDocument()
  expect(screen.queryByText(/NaN/)).not.toBeInTheDocument()
})
