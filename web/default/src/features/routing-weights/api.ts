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
import { isAxiosError } from 'axios'

import { api } from '@/lib/api'

import type {
  RoutingOptions,
  RoutingPool,
  RoutingPoolQuery,
  RoutingWeightUpdate,
} from './types'

const endpoint = '/api/channel/routing_weights'
// These errors are shown inline, including refresh and conflict recovery.
const inlineErrors = { skipBusinessError: true, skipErrorHandler: true }

type RoutingResponse<T> = { success: boolean; message?: string; data?: T }

export class RoutingWeightsError extends Error {
  constructor(
    message?: string,
    readonly status?: number
  ) {
    super(message)
  }
}

async function getRoutingData<T>(
  url: string,
  params: object,
  signal: AbortSignal
): Promise<T> {
  try {
    const { data } = await api.get<RoutingResponse<T>>(url, {
      ...inlineErrors,
      params,
      signal,
      disableDuplicate: true,
    })
    if (!data?.success || data.data == null) {
      throw new RoutingWeightsError(data?.message)
    }
    return data.data
  } catch (error) {
    if (isAxiosError<RoutingResponse<T>>(error) && !signal.aborted) {
      throw new RoutingWeightsError(
        error.response?.data?.message,
        error.response?.status
      )
    }
    throw error
  }
}

export function getRoutingOptions(group: string, signal: AbortSignal) {
  return getRoutingData<RoutingOptions>(
    `${endpoint}/options`,
    group ? { group } : {},
    signal
  )
}

export function getRoutingPool(query: RoutingPoolQuery, signal: AbortSignal) {
  return getRoutingData<RoutingPool>(endpoint, query, signal)
}

export async function updateRoutingWeights(update: RoutingWeightUpdate) {
  try {
    const { data } = await api.put<RoutingResponse<unknown>>(
      endpoint,
      update,
      inlineErrors
    )
    if (!data?.success) throw new RoutingWeightsError(data?.message)
  } catch (error) {
    if (isAxiosError<RoutingResponse<unknown>>(error)) {
      throw new RoutingWeightsError(
        error.response?.data?.message,
        error.response?.status
      )
    }
    throw error
  }
}
