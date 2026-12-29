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
import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  Box,
  ClipboardList,
  CreditCard,
  ChartNoAxesCombined,
  FileText,
  FlaskConical,
  Key,
  LayoutDashboard,
  ListTodo,
  MessageSquare,
  PlugZap,
  Radio,
  ReceiptText,
  ServerCog,
  Settings,
  ShieldCheck,
  Ticket,
  User,
  Users,
  Wallet,
  Workflow,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { SidebarBadges, SidebarData } from '@/components/layout/types'
import { getAdminInvoicePendingCount } from '@/features/invoices/api'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(badges: SidebarBadges = {}): SidebarData {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const userRole = user?.role ?? ROLE.GUEST
  const isAdmin = userRole >= ROLE.ADMIN
  const pendingInvoiceCountQuery = useQuery({
    queryKey: ['dashboard', 'invoice-applications', 'pending-count'],
    queryFn: async () => {
      const result = await getAdminInvoicePendingCount()
      return result.success ? (result.data?.pending_count ?? 0) : 0
    },
    enabled: isAdmin,
    refetchInterval: 60_000,
    retry: false,
  })
  const pendingInvoiceBadge =
    (pendingInvoiceCountQuery.data ?? 0) > 0
      ? String(pendingInvoiceCountQuery.data)
      : undefined

  return {
    navGroups: [
      {
        id: 'chat',
        title: t('Chat'),
        items: [
          {
            title: t('Playground'),
            url: '/playground',
            icon: FlaskConical,
          },
          {
            title: t('Chat'),
            icon: MessageSquare,
            type: 'chat-presets',
          },
        ],
      },
      {
        id: 'general',
        title: t('General'),
        items: [
          {
            title: t('Overview'),
            url: '/dashboard/overview',
            icon: Activity,
          },
          {
            title: t('Dashboard'),
            url: '/dashboard/models',
            icon: LayoutDashboard,
          },
          {
            title: t('API Keys'),
            url: '/keys',
            icon: Key,
          },
          {
            title: t('Usage Logs'),
            url: '/usage-logs/common',
            icon: FileText,
          },
          {
            title: t('Audit Logs'),
            url: '/usage-logs/audit',
            icon: ClipboardList,
          },
          {
            title: t('Task Logs'),
            url: '/usage-logs/task',
            activeUrls: ['/usage-logs/drawing'],
            configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
            icon: ListTodo,
          },
        ],
      },
      {
        id: 'personal',
        title: t('Personal'),
        items: [
          {
            title: t('Wallet'),
            url: '/wallet',
            icon: Wallet,
          },
          {
            title: t('Profile'),
            url: '/profile',
            icon: User,
          },
          {
            title: t('Security & Access'),
            url: '/security',
            icon: ShieldCheck,
          },
          {
            title: t('Self-service Invoicing'),
            url: '/invoices',
            icon: ReceiptText,
          },
        ],
      },
      {
        id: 'admin',
        title: t('Admin'),
        items: [
          {
            title: t('Channels'),
            url: '/channels',
            icon: Radio,
          },
          ...(hasPermission(
            user,
            ADMIN_PERMISSION_RESOURCES.CHANNEL,
            ADMIN_PERMISSION_ACTIONS.READ
          )
            ? [
                {
                  title: t('Channel balances'),
                  url: '/channel-balances' as const,
                  icon: Wallet,
                },
              ]
            : []),
          {
            title: t('Models'),
            url: '/models/metadata',
            icon: Box,
          },
          {
            title: t('Users'),
            url: '/users',
            icon: Users,
          },
          {
            title: t('Redemption Codes'),
            url: '/redemption-codes',
            icon: Ticket,
          },
          {
            title: t('Order Management'),
            icon: CreditCard,
            badge: pendingInvoiceBadge,
            badgeVariant: 'destructive',
            activeUrls: [
              '/dashboard/payment-overview',
              '/dashboard/payment-orders',
              '/dashboard/invoice-applications',
              '/dashboard/cost-profit',
              '/subscriptions',
            ],
            configUrls: [
              '/dashboard/payment-overview',
              '/dashboard/payment-orders',
              '/dashboard/invoice-applications',
              '/dashboard/cost-profit',
              '/subscriptions',
            ],
            items: [
              {
                title: t('Payment Overview'),
                url: '/dashboard/payment-overview',
                icon: Activity,
              },
              {
                title: t('Payment Orders'),
                url: '/dashboard/payment-orders',
                icon: FileText,
              },
              {
                title: t('Invoice Applications'),
                url: '/dashboard/invoice-applications',
                icon: ReceiptText,
                badge: pendingInvoiceBadge,
                badgeVariant: 'destructive',
              },
              {
                title: t('Cost & Profit'),
                url: '/dashboard/cost-profit',
                icon: ChartNoAxesCombined,
              },
              {
                title: t('Subscriptions'),
                url: '/subscriptions',
                icon: CreditCard,
              },
            ],
          },
          {
            title: t('System Info'),
            url: '/system-info',
            icon: ServerCog,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Plugins'),
            url: '/task-plugins',
            icon: PlugZap,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Request processing'),
            url: '/request-processing',
            icon: Workflow,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('System Settings'),
            url: '/system-settings/site',
            activeUrls: ['/system-settings'],
            icon: Settings,
            requiredRole: ROLE.SUPER_ADMIN,
            // Model pricing lives in System Settings.
            badge: badges.modelPricing,
          },
        ],
      },
    ],
  }
}
