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

import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import { DEFAULT_GROUP } from '../constants'
import {
  apiKeyRoutingModeSchema,
  apiKeyRoutingSchema,
  apiKeyRoutingStrategySchema,
  type ApiKey,
  type ApiKeyFormData,
  type ApiKeyRouting,
  type ApiKeyUpdateData,
} from '../types'

// ============================================================================
// Form Schema
// ============================================================================

export function getApiKeyRoutingStrategyLabels(t: TFunction) {
  return {
    default: t('Default order'),
    price: t('Prefer lower price'),
    latency: t('Prefer lower latency'),
    stability: t('Prefer stability'),
    throughput: t('Prefer higher throughput'),
  }
}

export function getApiKeyRoutingSummary(
  t: TFunction,
  routing: ApiKey['routing']
) {
  if (!routing) return null
  try {
    const parsed = apiKeyRoutingSchema.safeParse(JSON.parse(routing))
    if (!parsed.success) return null
    const route = parsed.data
    const label =
      route.mode === 'specific'
        ? t('Specific providers')
        : getApiKeyRoutingStrategyLabels(t)[route.strategy]
    const scope = route.groups?.length
      ? route.groups.join(', ')
      : t('All available groups')
    const excluded = route.excluded_groups?.length
      ? t('Excluding groups: {{groups}}', {
          groups: route.excluded_groups.join(', '),
        })
      : ''
    return { label, details: [scope, excluded].filter(Boolean).join(' · ') }
  } catch {
    return null
  }
}

export function normalizeRoutingProviderGroups(
  groups: readonly string[],
  availableRoutingGroups?: readonly string[] | null
): string[] {
  const allowed =
    availableRoutingGroups == null ? null : new Set(availableRoutingGroups)
  const normalized = new Set<string>()
  for (const raw of groups) {
    const group = raw.trim()
    if (!group || group === 'auto') continue
    if (allowed && !allowed.has(group)) continue
    normalized.add(group)
  }
  return [...normalized].sort()
}

export function getApiKeyFormSchema(
  t: TFunction,
  availableRoutingGroups: readonly string[] | null = null,
  availableRoutingProviders?: readonly string[] | null
) {
  return z
    .object({
      name: z.string().min(1, t('Please enter a name')),
      remain_quota_dollars: z.number().optional(),
      expired_time: z.date().optional(),
      unlimited_quota: z.boolean(),
      model_limits: z.array(z.string()),
      allow_ips: z.string().optional(),
      group: z.string().optional(),
      cross_group_retry: z.boolean().optional(),
      routingEnabled: z.boolean(),
      routingGroups: z.array(z.string()),
      automaticGroups: z.array(z.string()),
      excludedGroups: z.array(z.string()),
      routingMode: apiKeyRoutingModeSchema,
      routingProviders: z.array(z.string()),
      routingStrategy: apiKeyRoutingStrategySchema,
      ignoredProviders: z.array(z.string()),
      request_compatibility_enabled: z.boolean(),
      upstream_timeout: z.number().min(0, t('流式总时长不能为负数')),
      first_byte_timeout: z.number().min(0, t('首字超时时间不能为负数')).nullable(),
      non_stream_upstream_timeout: z
        .number()
        .min(0, t('非流式超时时间不能为负数')),
      tokenCount: z.number().min(1).optional(),
    })
    .superRefine((data, ctx) => {
      if (data.routingEnabled && data.routingMode === 'specific') {
        let message: string | undefined
        if (!availableRoutingGroups) {
          message = t(
            'Available routing groups have not loaded. Try again or turn off custom routing.'
          )
        } else if (data.routingGroups.length === 0) {
          message = t('Select at least one routing group.')
        } else if (
          data.routingGroups.some(
            (group) =>
              !group.trim() ||
              group === 'auto' ||
              !availableRoutingGroups.includes(group)
          )
        ) {
          message = t('Remove routing groups that are no longer available.')
        }
        if (message) {
          ctx.addIssue({ code: 'custom', path: ['routingGroups'], message })
        }
      }

      if (
        data.routingEnabled &&
        data.routingMode === 'auto' &&
        data.automaticGroups.some(
          (group) =>
            !group.trim() ||
            group === 'auto' ||
            (availableRoutingGroups && !availableRoutingGroups.includes(group))
        )
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['automaticGroups'],
          message: t('Remove routing groups that are no longer available.'),
        })
      }

      if (
        data.routingEnabled &&
        data.routingMode === 'auto' &&
        data.excludedGroups.length > 0
      ) {
        const excluded = new Set(data.excludedGroups)
        const scope = data.automaticGroups.length
          ? data.automaticGroups
          : availableRoutingGroups
        let message: string | undefined
        if (data.excludedGroups.length > 50) {
          message = t('Exclude at most 50 groups.')
        } else if (
          data.excludedGroups.some(
            (group) => !group || group !== group.trim() || group === 'auto'
          )
        ) {
          message = t('Exclude only concrete groups.')
        } else if (
          availableRoutingGroups &&
          data.excludedGroups.some(
            (group) => !availableRoutingGroups.includes(group)
          )
        ) {
          message = t('Remove routing groups that are no longer available.')
        } else if (
          scope?.length &&
          scope.every((group) => excluded.has(group))
        ) {
          message = t('Keep at least one available routing group.')
        }
        if (message) {
          ctx.addIssue({ code: 'custom', path: ['excludedGroups'], message })
        }
      }

      if (data.routingEnabled && data.routingMode === 'specific') {
        const excluded = new Set(
          data.ignoredProviders.map((provider) => provider.trim().toLowerCase())
        )
        if (data.routingProviders.length === 0) {
          ctx.addIssue({
            code: 'custom',
            path: ['routingProviders'],
            message: t('Select at least one provider.'),
          })
        } else if (
          data.routingProviders.some((provider) =>
            excluded.has(provider.trim().toLowerCase())
          )
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['routingProviders'],
            message: t('A provider cannot be both prioritized and excluded.'),
          })
        } else if (availableRoutingProviders !== undefined) {
          if (availableRoutingProviders === null) {
            ctx.addIssue({
              code: 'custom',
              path: ['routingProviders'],
              message: t(
                'Available routing providers have not loaded. Try again or switch to automatic routing.'
              ),
            })
          } else {
            const availableProviderSet = new Set(
              availableRoutingProviders.map((provider) =>
                provider.trim().toLowerCase()
              )
            )
            if (
              data.routingProviders.some(
                (provider) =>
                  !availableProviderSet.has(provider.trim().toLowerCase())
              )
            ) {
              ctx.addIssue({
                code: 'custom',
                path: ['routingProviders'],
                message: t(
                  'Remove providers that are not available in the selected groups.'
                ),
              })
            }
          }
        }
      }

      if (data.unlimited_quota) {
        return
      }

      if (
        data.remain_quota_dollars === undefined ||
        data.remain_quota_dollars < 0
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['remain_quota_dollars'],
          message: t('Quota must be zero or greater'),
        })
      }
    })
}

export type ApiKeyFormValues = z.infer<ReturnType<typeof getApiKeyFormSchema>>

// ============================================================================
// Form Defaults
// ============================================================================

export const API_KEY_FORM_DEFAULT_VALUES: ApiKeyFormValues = {
  name: '',
  remain_quota_dollars: 10,
  expired_time: undefined,
  unlimited_quota: true,
  model_limits: [],
  allow_ips: '',
  group: DEFAULT_GROUP,
  cross_group_retry: true,
  routingEnabled: false,
  routingGroups: [],
  automaticGroups: [],
  excludedGroups: [],
  routingMode: 'auto',
  routingProviders: [],
  routingStrategy: 'default',
  ignoredProviders: [],
  request_compatibility_enabled: true,
  upstream_timeout: 0,
  first_byte_timeout: null,
  non_stream_upstream_timeout: 0,
  tokenCount: 1,
}

export function getApiKeyFormDefaultValues(
  defaultUseAutoGroup: boolean
): ApiKeyFormValues {
  return {
    ...API_KEY_FORM_DEFAULT_VALUES,
    group: defaultUseAutoGroup ? 'auto' : DEFAULT_GROUP,
    cross_group_retry: defaultUseAutoGroup,
  }
}

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform form data to API payload
 */
export function transformFormDataToPayload(
  data: ApiKeyFormValues
): ApiKeyFormData {
  const groups =
    data.routingMode === 'specific' ? data.routingGroups : data.automaticGroups
  const routing: ApiKeyRouting | undefined = data.routingEnabled
    ? {
        ...(groups.length > 0 && { groups }),
        ...(data.routingMode === 'auto' &&
          data.excludedGroups.length > 0 && {
            excluded_groups: data.excludedGroups,
          }),
        mode: data.routingMode,
        providers: data.routingMode === 'specific' ? data.routingProviders : [],
        strategy:
          data.routingMode === 'auto' ? data.routingStrategy : 'default',
        ignored_providers: data.ignoredProviders,
      }
    : undefined

  return {
    name: data.name,
    remain_quota: data.unlimited_quota
      ? 0
      : parseQuotaFromDollars(data.remain_quota_dollars || 0),
    expired_time: data.expired_time
      ? Math.floor(data.expired_time.getTime() / 1000)
      : -1,
    unlimited_quota: data.unlimited_quota,
    model_limits_enabled: data.model_limits.length > 0,
    model_limits: data.model_limits.join(','),
    allow_ips: data.allow_ips || '',
    group: data.group || '',
    cross_group_retry: data.group === 'auto' ? !!data.cross_group_retry : false,
    routing: routing ? JSON.stringify(routing) : '',
    request_compatibility_enabled: data.request_compatibility_enabled,
    upstream_timeout: data.upstream_timeout,
    first_byte_timeout: data.first_byte_timeout ?? null,
    non_stream_upstream_timeout: data.non_stream_upstream_timeout,
  }
}

// A settings save is not a quota edit. Compare to the displayed amount to
// avoid manufacturing edits via currency rounding; send the raw SQL units
// only as the snapshot for an intentional edit.
export function transformFormDataToUpdatePayload(
  data: ApiKeyFormValues,
  snapshot: ApiKey
): ApiKeyUpdateData {
  const { remain_quota, unlimited_quota, ...settings } =
    transformFormDataToPayload(data)
  const modeChanged = unlimited_quota !== snapshot.unlimited_quota
  const amountChanged =
    !unlimited_quota &&
    (modeChanged ||
      (data.remain_quota_dollars ?? 0) !== quotaUnitsToDollars(snapshot.remain_quota))
  return {
    ...settings,
    id: snapshot.id,
    ...(modeChanged || amountChanged
      ? {
          quota_update: {
            expected_remain_quota: snapshot.remain_quota,
            expected_unlimited_quota: snapshot.unlimited_quota,
            ...(modeChanged && { unlimited_quota }),
            ...(amountChanged && { remain_quota }),
          },
        }
      : {}),
  }
}

/**
 * Transform API key data to form defaults
 */
export function transformApiKeyToFormDefaults(
  apiKey: ApiKey
): ApiKeyFormValues {
  // Do not turn an unreadable saved configuration into a disabled form.
  const routing = apiKey.routing
    ? apiKeyRoutingSchema.nullable().parse(JSON.parse(apiKey.routing))
    : null
  const routingMode = routing?.mode ?? 'auto'
  const groups = routing?.groups ?? []
  const automaticGroups = groups
    .map((group) => group.trim())
    .filter(
      (group, index, list) =>
        group !== '' && group !== 'auto' && list.indexOf(group) === index
    )

  return {
    name: apiKey.name,
    remain_quota_dollars: apiKey.unlimited_quota
      ? 0
      : quotaUnitsToDollars(apiKey.remain_quota),
    expired_time:
      apiKey.expired_time > 0
        ? new Date(apiKey.expired_time * 1000)
        : undefined,
    unlimited_quota: apiKey.unlimited_quota,
    model_limits: apiKey.model_limits
      ? apiKey.model_limits.split(',').filter(Boolean)
      : [],
    allow_ips: apiKey.allow_ips || '',
    group: apiKey.group || DEFAULT_GROUP,
    cross_group_retry: !!apiKey.cross_group_retry,
    routingEnabled: routing != null,
    routingGroups: routingMode === 'specific' ? [...groups] : [],
    automaticGroups,
    excludedGroups: [...(routing?.excluded_groups ?? [])],
    routingMode,
    routingProviders: [...(routing?.providers ?? [])],
    routingStrategy: routing?.strategy ?? 'default',
    ignoredProviders: [...(routing?.ignored_providers ?? [])],
    // Missing/null is a legacy token; never replace an explicit false.
    request_compatibility_enabled: apiKey.request_compatibility_enabled ?? true,
    upstream_timeout: apiKey.upstream_timeout,
    first_byte_timeout: apiKey.first_byte_timeout ?? null,
    non_stream_upstream_timeout:
      apiKey.non_stream_upstream_timeout ?? apiKey.upstream_timeout,
    tokenCount: 1,
  }
}
