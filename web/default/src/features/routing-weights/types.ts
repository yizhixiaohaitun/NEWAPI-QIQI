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
export type RoutingOptions = { groups: string[]; models: string[] }

export type RoutingPoolQuery = {
  group: string
  model: string
  path: string
  retry?: string
  excluded?: string
}

export type RoutingRow = {
  id: number
  name: string
  manual_weight: string
  manual_priority: string
  source_weight: string
  source_priority: string
  in_pool: boolean
  reason:
    | 'in_pool'
    | 'not_matched'
    | 'path_mismatch'
    | 'other_priority'
    | 'excluded'
    | 'disabled'
    | 'no_tickets'
    | 'single_candidate'
    | 'missing_channel'
  tickets: string
  chance_percent: string | null
  baseline_chance_percent?: string | null
  health: {
    state: 'disabled' | 'no_samples' | 'insufficient' | 'full' | 'reduced'
    multiplier: number
    successes: number
    failures: number
    last_sample_at: number | null
    failure_reasons: Record<string, number>
  }
}

export type RoutingPool = {
  node: string
  node_started_at: number
  observed_at: number
  memory_cache: boolean
  adaptive_enabled: boolean
  window_size: number
  minimum_samples: number
  matched_model: string
  priority: string | null
  total_tickets: string
  rows: RoutingRow[]
}

export type RoutingWeightUpdate = {
  id: number
  weight: string
  priority: string
  expected_weight: string
  expected_priority: string
}
