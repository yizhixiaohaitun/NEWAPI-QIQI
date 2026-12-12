/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { defaultLiveSettings, validNumericSetting } from './live-probe'
import type {
  ChannelLiveProbePolicy,
  LiveModelProbeSettings,
  ModelProbeSummary,
  ProbeAction,
  ProbeHistory,
  ProbeResult,
} from './types'

function isObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function booleanOr(value: unknown, fallback: boolean): boolean {
  return typeof value === 'boolean' ? value : fallback
}

function integerOrNull(value: unknown): number | null {
  return typeof value === 'number' && Number.isSafeInteger(value) ? value : null
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function parsePolicies(value: unknown): Record<string, ChannelLiveProbePolicy> {
  if (!isObject(value)) return {}
  const policies: LiveModelProbeSettings['channel_policies'] = {}
  for (const [id, policy] of Object.entries(value)) {
    if (
      !/^[1-9]\d*$/.test(id) ||
      !Number.isSafeInteger(Number(id)) ||
      !isObject(policy)
    ) {
      continue
    }
    if (
      typeof policy.alert_enabled !== 'boolean' &&
      typeof policy.enforce_enabled !== 'boolean'
    ) {
      continue
    }
    policies[id] = {
      alert_enabled: policy.alert_enabled === true,
      enforce_enabled: policy.enforce_enabled === true,
    }
  }
  return policies
}

export function serializeLiveSettings(
  settings: LiveModelProbeSettings
): LiveModelProbeSettings {
  return {
    enabled: settings.enabled,
    scope: settings.scope,
    threshold_percent: settings.threshold_percent,
    min_delta_tokens: settings.min_delta_tokens,
    notify_cooldown_minutes: settings.notify_cooldown_minutes,
    skip_enforce_on_media: settings.skip_enforce_on_media,
    default_alert_enabled: settings.default_alert_enabled,
    default_enforce_enabled: settings.default_enforce_enabled,
    channel_policies: parsePolicies(settings.channel_policies),
  }
}

export function parseLiveSettings(
  value: unknown
): LiveModelProbeSettings | null {
  if (
    !isObject(value) ||
    typeof value.enabled !== 'boolean' ||
    (value.scope !== 'selected_channels' && value.scope !== 'all_channels')
  ) {
    return null
  }
  const defaults = defaultLiveSettings
  return {
    enabled: value.enabled,
    scope: value.scope,
    threshold_percent: validNumericSetting(
      'threshold_percent',
      value.threshold_percent
    )
      ? value.threshold_percent
      : defaults.threshold_percent,
    min_delta_tokens: validNumericSetting(
      'min_delta_tokens',
      value.min_delta_tokens
    )
      ? value.min_delta_tokens
      : defaults.min_delta_tokens,
    notify_cooldown_minutes: validNumericSetting(
      'notify_cooldown_minutes',
      value.notify_cooldown_minutes
    )
      ? value.notify_cooldown_minutes
      : defaults.notify_cooldown_minutes,
    skip_enforce_on_media: booleanOr(
      value.skip_enforce_on_media,
      defaults.skip_enforce_on_media
    ),
    default_alert_enabled: booleanOr(
      value.default_alert_enabled,
      defaults.default_alert_enabled
    ),
    default_enforce_enabled: booleanOr(
      value.default_enforce_enabled,
      defaults.default_enforce_enabled
    ),
    channel_policies: parsePolicies(value.channel_policies),
  }
}

const actions: readonly ProbeAction[] = [
  'alert_only',
  'retried',
  'blocked',
  'stream_rewritten',
  'media_alert_only',
]

export function parseProbeResult(value: unknown): ProbeResult | null {
  if (!isObject(value)) return null
  const id = integerOrNull(value.id)
  if (id === null || id <= 0) return null
  return {
    id,
    created_at: integerOrNull(value.created_at) ?? 0,
    source:
      value.source === 'live' || value.source === 'active' ? value.source : '',
    is_stream:
      typeof value.is_stream === 'boolean' ? value.is_stream : undefined,
    channel_id: integerOrNull(value.channel_id) ?? 0,
    channel_name: text(value.channel_name),
    request_model: text(value.request_model),
    declared_model: text(value.declared_model),
    actual_model: text(value.actual_model),
    id_status: text(value.id_status),
    expected_tokens: integerOrNull(value.expected_tokens),
    actual_tokens: integerOrNull(value.actual_tokens),
    rewritten_tokens: integerOrNull(value.rewritten_tokens),
    token_delta: integerOrNull(value.token_delta),
    token_tolerance: integerOrNull(value.token_tolerance) ?? 0,
    token_status: text(value.token_status),
    action_taken: actions.find((action) => action === value.action_taken),
    notified: typeof value.notified === 'boolean' ? value.notified : undefined,
    request_id: text(value.request_id),
    conclusion: text(value.conclusion),
    error: text(value.error),
  }
}

const summaryFields = [
  'total_checked',
  'live_anomaly_count',
  'retried_count',
  'rewritten_count',
  'alert_only_count',
] as const

export function parseProbeHistory(value: unknown): ProbeHistory | null {
  if (
    !isObject(value) ||
    (!Array.isArray(value.results) && value.results !== null)
  ) {
    return null
  }
  const results = (value.results ?? [])
    .map(parseProbeResult)
    .filter((result) => result !== null)
  if (!isObject(value.summary)) return { results }
  const summary: Partial<ModelProbeSummary> = {}
  for (const field of summaryFields) {
    const count = integerOrNull(value.summary[field])
    if (count !== null && count >= 0) summary[field] = count
  }
  return { results, summary }
}

export function supportsLiveHistory(history?: ProbeHistory): boolean {
  // The legacy response has neither live counters nor explicit source fields.
  return (
    !!history &&
    (Object.keys(history.summary ?? {}).length > 0 ||
      history.results.some(
        ({ source }) => source === 'live' || source === 'active'
      ))
  )
}
