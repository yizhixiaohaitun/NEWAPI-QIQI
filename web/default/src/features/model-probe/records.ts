/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { relativeTokenDelta } from './live-probe'
import type { ProbeAction, ProbeResult, ProbeSource } from './types'

export function recordSource(result: ProbeResult): Exclude<ProbeSource, 'all'> {
  // Only manual probes existed before the server began setting `source`.
  return result.source === 'live' ? 'live' : 'active'
}

export type RecordDisposition =
  | ProbeAction
  | 'pass'
  | 'unknown'
  | 'deviation'
  | 'failed'

export function recordDisposition(result: ProbeResult): RecordDisposition {
  const live = recordSource(result) === 'live'
  if (live && result.action_taken) return result.action_taken
  if (result.error || result.conclusion === 'failed') return 'failed'
  if (
    ['suspicious', 'anomaly', 'mismatch'].includes(result.conclusion) ||
    ['mismatch', 'anomaly', 'deviation', 'suspicious'].includes(
      result.token_status
    ) ||
    (!live && result.id_status === 'mismatch')
  ) {
    return 'deviation'
  }
  if (
    result.conclusion === 'passed' ||
    (live && ['match', 'passed'].includes(result.token_status))
  ) {
    return 'pass'
  }
  return 'unknown'
}

export function isAnomaly(result: ProbeResult): boolean {
  const action = recordDisposition(result)
  return action !== 'pass' && action !== 'unknown'
}

// This is a window of retained records, never a substitute for cumulative API counters.
export function countRecentLiveRecords(results: ProbeResult[]) {
  const counts = { live_anomaly_count: 0, retried_count: 0, rewritten_count: 0 }
  for (const result of results) {
    if (recordSource(result) !== 'live') continue
    if (isAnomaly(result)) counts.live_anomaly_count += 1
    if (result.action_taken === 'retried') counts.retried_count += 1
    if (result.action_taken === 'stream_rewritten') counts.rewritten_count += 1
  }
  return counts
}

export function visibleProbeRecords(
  results: ProbeResult[],
  source: ProbeSource
): ProbeResult[] {
  const priority = (result: ProbeResult) => {
    if (!isAnomaly(result)) return 2
    return recordSource(result) === 'live' ? 0 : 1
  }
  // The legacy server ignores `source`. Don't list old manual runs as live traffic.
  return results
    .filter((result) => source === 'all' || recordSource(result) === source)
    .sort(
      (a, b) =>
        priority(a) - priority(b) || b.created_at - a.created_at || b.id - a.id
    )
}

export function recordTokenDeviation(result: ProbeResult) {
  let delta = result.token_delta
  if (
    delta === null &&
    result.expected_tokens !== null &&
    result.actual_tokens !== null
  ) {
    delta = result.actual_tokens - result.expected_tokens
  }
  return { delta, percent: relativeTokenDelta(result.expected_tokens, delta) }
}
