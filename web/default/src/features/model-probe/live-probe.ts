/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import type {
  ChannelLiveProbePolicy,
  LiveModelProbeSettings,
  ProbeChannel,
} from './types'

const offPolicy: ChannelLiveProbePolicy = {
  alert_enabled: false,
  enforce_enabled: false,
}

export const settingLimits = {
  threshold_percent: { min: 5, max: 500 },
  min_delta_tokens: { min: 10, max: 100_000 },
  notify_cooldown_minutes: { min: 1, max: 1_440 },
} as const

export type NumericSetting = keyof typeof settingLimits

export const defaultLiveSettings: LiveModelProbeSettings = {
  enabled: false,
  scope: 'selected_channels',
  threshold_percent: 30,
  min_delta_tokens: 200,
  notify_cooldown_minutes: 15,
  skip_enforce_on_media: true,
  default_alert_enabled: true,
  default_enforce_enabled: false,
  channel_policies: {},
}

export const livePresets = {
  observe: {
    threshold_percent: 30,
    min_delta_tokens: 200,
    default_enforce_enabled: false,
  },
  standard: {
    threshold_percent: 30,
    min_delta_tokens: 200,
    default_enforce_enabled: true,
  },
  strict: {
    threshold_percent: 20,
    min_delta_tokens: 100,
    default_enforce_enabled: true,
  },
} as const

export type LivePreset = keyof typeof livePresets

export function applyLivePreset(
  settings: LiveModelProbeSettings,
  preset: LivePreset
): LiveModelProbeSettings {
  return {
    ...settings,
    ...livePresets[preset],
    enabled: true,
    default_alert_enabled: true,
  }
}

export function matchingLivePreset(
  settings: LiveModelProbeSettings
): LivePreset | undefined {
  if (!settings.enabled || !settings.default_alert_enabled) return undefined
  return (Object.keys(livePresets) as LivePreset[]).find((key) => {
    const preset = livePresets[key]
    return (
      preset.threshold_percent === settings.threshold_percent &&
      preset.min_delta_tokens === settings.min_delta_tokens &&
      preset.default_enforce_enabled === settings.default_enforce_enabled
    )
  })
}

export function validNumericSetting(
  field: NumericSetting,
  value: unknown
): value is number {
  const { min, max } = settingLimits[field]
  return (
    typeof value === 'number' &&
    Number.isInteger(value) &&
    value >= min &&
    value <= max
  )
}

export function defaultChannelPolicy(
  settings: LiveModelProbeSettings
): ChannelLiveProbePolicy {
  return {
    alert_enabled: settings.default_alert_enabled,
    enforce_enabled: settings.default_enforce_enabled,
  }
}

export function channelPolicy(
  settings: LiveModelProbeSettings,
  id: number
): ChannelLiveProbePolicy {
  return (
    settings.channel_policies[String(id)] ??
    (settings.scope === 'all_channels'
      ? defaultChannelPolicy(settings)
      : offPolicy)
  )
}

export function samePolicy(
  a?: ChannelLiveProbePolicy,
  b?: ChannelLiveProbePolicy
): boolean {
  return (
    a?.alert_enabled === b?.alert_enabled &&
    a?.enforce_enabled === b?.enforce_enabled
  )
}

export function equalLiveSettings(
  a: LiveModelProbeSettings,
  b: LiveModelProbeSettings
): boolean {
  if (a === b) return true
  const { channel_policies: aPolicies, ...aOptions } = a
  const { channel_policies: bPolicies, ...bOptions } = b
  return (
    (Object.keys(aOptions) as (keyof typeof aOptions)[]).every((key) =>
      Object.is(aOptions[key], bOptions[key])
    ) &&
    Object.keys(aPolicies).length === Object.keys(bPolicies).length &&
    Object.entries(aPolicies).every(([id, policy]) =>
      samePolicy(policy, bPolicies[id])
    )
  )
}

export function updateChannelPolicies(
  settings: LiveModelProbeSettings,
  ids: number[],
  patch: Partial<ChannelLiveProbePolicy>
): LiveModelProbeSettings {
  const policies = { ...settings.channel_policies }
  for (const id of ids) {
    const current = channelPolicy(settings, id)
    const updated = { ...current, ...patch }
    if (!samePolicy(current, updated)) policies[String(id)] = updated
  }
  return { ...settings, channel_policies: policies }
}

export function resetChannelPolicy(
  settings: LiveModelProbeSettings,
  id: number
): LiveModelProbeSettings {
  const policies = { ...settings.channel_policies }
  delete policies[String(id)]
  return { ...settings, channel_policies: policies }
}

export function turnOffAllChannelPolicies(
  settings: LiveModelProbeSettings
): LiveModelProbeSettings {
  return {
    ...settings,
    default_alert_enabled: false,
    default_enforce_enabled: false,
    channel_policies: {},
  }
}

export type ChannelFilter = 'all' | 'monitoring' | 'enforcing'

export function filterProbeChannels(
  channels: ProbeChannel[],
  settings: LiveModelProbeSettings,
  query: string,
  filter: ChannelFilter
): ProbeChannel[] {
  const term = query.trim().toLowerCase()
  return channels.filter((channel) => {
    const policy = channelPolicy(settings, channel.id)
    if (filter === 'enforcing' && !policy.enforce_enabled) return false
    if (
      filter === 'monitoring' &&
      !policy.alert_enabled &&
      !policy.enforce_enabled
    ) {
      return false
    }
    return (
      !term ||
      channel.name.toLowerCase().includes(term) ||
      `#${channel.id}`.includes(term) ||
      channel.models.some((model) => model.toLowerCase().includes(term))
    )
  })
}

export function relativeTokenDelta(
  expected: number | null,
  delta: number | null
): number | null {
  if (expected === null || expected <= 0 || delta === null) return null
  return (delta / expected) * 100
}

export type PreviewAction =
  | 'unavailable'
  | 'unmonitored'
  | 'pass'
  | 'alert_only'
  | 'media_alert_only'
  | 'retried'
  | 'stream_rewritten'

export type PreviewInput = {
  expected: number
  actual: number
  stream: boolean
  media: boolean
  search?: boolean
  channelId?: number
}

export type PreviewResult = {
  action: PreviewAction
  delta: number | null
  percent: number | null
  meetsPercent: boolean
  meetsMinimum: boolean
  notify: boolean
  rewrittenTokens: number | null
}

export function estimateLiveProbe(
  settings: LiveModelProbeSettings,
  input: PreviewInput
): PreviewResult {
  const result: PreviewResult = {
    action: 'unavailable',
    delta: null,
    percent: null,
    meetsPercent: false,
    meetsMinimum: false,
    notify: false,
    rewrittenTokens: null,
  }
  if (
    !validNumericSetting('threshold_percent', settings.threshold_percent) ||
    !validNumericSetting('min_delta_tokens', settings.min_delta_tokens) ||
    !Number.isSafeInteger(input.expected) ||
    input.expected <= 0 ||
    !Number.isSafeInteger(input.actual) ||
    input.actual <= 0
  ) {
    return result
  }

  const delta = input.actual - input.expected
  result.delta = delta
  result.percent = relativeTokenDelta(input.expected, delta)
  // Match the live relay: exceed the percentage threshold and meet the token floor.
  result.meetsPercent =
    delta * 100 > input.expected * settings.threshold_percent
  result.meetsMinimum = delta >= settings.min_delta_tokens
  const policy =
    input.channelId === undefined
      ? defaultChannelPolicy(settings)
      : channelPolicy(settings, input.channelId)

  if (!settings.enabled || (!policy.alert_enabled && !policy.enforce_enabled)) {
    result.action = 'unmonitored'
  } else if (!result.meetsPercent || !result.meetsMinimum) {
    result.action = 'pass'
  } else {
    result.notify = policy.alert_enabled
    if (input.search || (input.media && settings.skip_enforce_on_media)) {
      result.action = 'media_alert_only'
    } else if (!policy.enforce_enabled) result.action = 'alert_only'
    else if (input.stream) {
      result.action = 'stream_rewritten'
      result.rewrittenTokens = input.expected
    } else result.action = 'retried'
  }
  return result
}

// Used directly by the preview so the displayed copy cannot drift from the decision.
export const previewActionKeys = {
  unavailable: 'modelProbe.preview.unavailable',
  unmonitored: 'modelProbe.preview.unmonitored',
  pass: 'modelProbe.preview.pass',
  alert_only: 'modelProbe.preview.alertOnly',
  media_alert_only: 'modelProbe.preview.mediaOnly',
  retried: 'modelProbe.preview.retry',
  stream_rewritten: 'modelProbe.preview.rewrite',
} as const satisfies Record<PreviewAction, string>
