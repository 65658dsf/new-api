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
import type { TFunction } from 'i18next'
import { z } from 'zod'

export function monitorSchema(
  t: TFunction,
  previous?: { base_url: string; provider: string }
) {
  const required = t('This field is required')
  const invalid = t('Invalid parameters')
  return z
    .object({
      provider: z.enum(['newapi', 'sub2api']),
      name: z.string().trim().min(1, required).max(128, invalid),
      base_url: z
        .string()
        .trim()
        .url(invalid)
        .regex(/^https:\/\//, invalid)
        .max(1024, invalid),
      token: z.string().trim().max(4096, invalid),
      threshold: z.number({ error: invalid }).min(0, invalid),
      interval_seconds: z
        .number({ error: invalid })
        .int(invalid)
        .min(60, invalid)
        .max(86400, invalid),
      enabled: z.boolean(),
      channel_ids: z.array(z.number().int().positive()),
    })
    .superRefine((value, ctx) => {
      const base = value.base_url.replace(/\/+$/, '')
      const target =
        value.provider === 'sub2api' ? base.replace(/\/v1$/, '') : base
      if (
        !value.token &&
        (previous?.base_url !== target || previous.provider !== value.provider)
      ) {
        ctx.addIssue({ code: 'custom', path: ['token'], message: required })
      }
    })
}

export type MonitorForm = z.infer<ReturnType<typeof monitorSchema>>

export function mailSchema(t: TFunction, previousID?: string) {
  const required = t('This field is required')
  const invalid = t('Invalid parameters')
  return z
    .object({
      email: z
        .string()
        .trim()
        .email(t('Invalid email address'))
        .max(254, invalid),
      client_id: z.string().trim().min(1, required).max(255, invalid),
      client_secret: z.string().trim().max(4096, invalid),
    })
    .refine(
      (value) => !!value.client_secret || previousID === value.client_id,
      { path: ['client_secret'], message: required }
    )
}

export type MailForm = z.infer<ReturnType<typeof mailSchema>>
