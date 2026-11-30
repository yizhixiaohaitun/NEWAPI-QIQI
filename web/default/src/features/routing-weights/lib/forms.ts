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
import { z } from 'zod'

import type { RoutingPoolQuery } from '../types'

export const DEFAULT_ROUTING_EXPERIENCE = 'nonstream'

export const routingExperienceLabels = {
  stream: 'Streaming response',
  nonstream: 'Non-streaming response',
} as const satisfies Record<RoutingPoolQuery['experience'], string>

export const routingQuerySchema = z.object({
  experience: z
    .enum(['stream', 'nonstream'], 'Select a response mode.')
    .default(DEFAULT_ROUTING_EXPERIENCE),
  group: z
    .string()
    .trim()
    .min(1, 'Select an actual group.')
    .refine((v) => v !== 'auto', 'Select an actual group.'),
  // Health and model matching use the original request model, including aliases.
  model: z
    .string()
    .refine(
      (model) => model.trim() !== '',
      'Enter the model name sent by the client.'
    ),
  path: z
    .string()
    .trim()
    .regex(
      /^\/[^\s?#]*$/,
      'Enter an API path starting with /, without a query string or fragment.'
    ),
  retry: z
    .string()
    .trim()
    .regex(/^\d*$/, 'Enter a non-negative integer for the retry index.'),
  excluded: z
    .string()
    .trim()
    .refine(
      (v) => !v || v.split(',').every((id) => /^0*[1-9]\d*$/.test(id.trim())),
      'Enter positive channel IDs separated by commas.'
    ),
})

export const routingUpdateSchema = z.object({
  weight: z
    .string()
    .trim()
    .refine(
      (v) => /^\d+$/.test(v) && Number(v) <= 2147483647,
      'Weight must be an integer from 0 to 2147483647.'
    ),
  priority: z
    .string()
    .trim()
    .refine((v) => {
      if (!/^[+-]?\d+$/.test(v)) return false
      const value = BigInt(v)
      return value >= -9223372036854775808n && value <= 9223372036854775807n
    }, 'Priority must be a signed 64-bit integer.'),
})

export type RoutingQueryForm = z.infer<typeof routingQuerySchema>
export type RoutingUpdateForm = z.infer<typeof routingUpdateSchema>

export function toRoutingPoolQuery({
  group,
  model,
  path,
  retry,
  excluded,
  experience,
}: RoutingQueryForm): RoutingPoolQuery {
  return {
    group,
    model,
    path,
    retry: retry || undefined,
    excluded: excluded
      ? excluded
          .split(',')
          .map((id) => id.trim())
          .join(',')
      : undefined,
    experience,
  }
}
