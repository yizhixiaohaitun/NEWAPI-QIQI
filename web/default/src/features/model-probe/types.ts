/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
export type ChannelLiveProbePolicy = {
  alert_enabled: boolean
  enforce_enabled: boolean
}

export type LiveModelProbeSettings = {
  enabled: boolean
  scope: 'selected_channels' | 'all_channels'
  threshold_percent: number
  min_delta_tokens: number
  notify_cooldown_minutes: number
  skip_enforce_on_media: boolean
  default_alert_enabled: boolean
  default_enforce_enabled: boolean
  channel_policies: Record<string, ChannelLiveProbePolicy>
}

export type ProbeChannel = {
  id: number
  name: string
  status: number
  models: string[]
  testModel: string
}

export type ProbeSource = 'all' | 'live' | 'active'
export type ProbeAction =
  | 'alert_only'
  | 'retried'
  | 'blocked'
  | 'stream_rewritten'
  | 'media_alert_only'

export type ProbeResult = {
  id: number
  created_at: number
  source?: Exclude<ProbeSource, 'all'> | ''
  is_stream?: boolean
  channel_id: number
  channel_name: string
  request_model: string
  declared_model: string
  actual_model: string
  id_status: string
  expected_tokens: number | null
  actual_tokens: number | null
  rewritten_tokens?: number | null
  token_delta: number | null
  token_tolerance: number
  token_status: string
  action_taken?: ProbeAction | ''
  notified?: boolean
  request_id?: string
  conclusion: string
  error: string
}

export type ModelProbeSummary = {
  total_checked: number
  live_anomaly_count: number
  retried_count: number
  rewritten_count: number
  alert_only_count: number
}

export type ProbeHistory = {
  results: ProbeResult[]
  summary?: Partial<ModelProbeSummary>
}
