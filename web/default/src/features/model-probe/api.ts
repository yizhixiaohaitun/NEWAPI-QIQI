/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { isAxiosError } from 'axios'

import { getChannels } from '@/features/channels/api'
import { api, type ApiRequestConfig } from '@/lib/api'

import {
  parseLiveSettings,
  parseProbeHistory,
  parseProbeResult,
  serializeLiveSettings,
  supportsLiveHistory,
} from './payloads'
import type {
  LiveModelProbeSettings,
  ProbeChannel,
  ProbeResult,
  ProbeSource,
} from './types'

const historyPath = '/api/channel/model_probe'
const settingsPath = `${historyPath}/settings`
const probeConfig: ApiRequestConfig = {
  skipBusinessError: true,
  skipErrorHandler: true,
}
export const historyLimit = 50
export const historyRefreshSeconds = 10
export const historyQueryKey = ['model-probe', 'history'] as const
export const settingsQueryKey = ['model-probe', 'settings'] as const
export const channelsQueryKey = ['model-probe', 'channels'] as const

type ResponseBody = { success?: boolean; message?: string; data?: unknown }

export function probeHttpStatus(error: unknown): number | undefined {
  return isAxiosError(error) ? error.response?.status : undefined
}

export async function getLiveSettings(
  signal?: AbortSignal
): Promise<LiveModelProbeSettings | null> {
  try {
    const { data } = await api.get<ResponseBody>(settingsPath, {
      ...probeConfig,
      signal,
      disableDuplicate: true,
    })
    if (data?.success === false) throw new Error(data.message)
    return data?.success === true ? parseLiveSettings(data.data) : null
  } catch (error) {
    const status = probeHttpStatus(error)
    // Older deployments may have no settings route or return their SPA fallback.
    if (status === 404 || status === 405) return null
    throw error
  }
}

export async function saveLiveSettings(
  settings: LiveModelProbeSettings
): Promise<LiveModelProbeSettings> {
  const { data } = await api.put<ResponseBody>(
    settingsPath,
    serializeLiveSettings(settings),
    probeConfig
  )
  const stored = data?.success === true ? parseLiveSettings(data.data) : null
  if (!stored) throw new Error(data?.message)
  return stored
}

export async function getProbeHistory(
  source: ProbeSource,
  signal?: AbortSignal
) {
  const { data } = await api.get<ResponseBody>(historyPath, {
    ...probeConfig,
    params: { limit: historyLimit, source },
    disableDuplicate: true,
    signal,
  })
  const history = data?.success === true ? parseProbeHistory(data.data) : null
  if (!history) throw new Error(data?.message)
  return history
}

export async function clearProbeHistory(
  source: ProbeSource
): Promise<number | undefined> {
  // A legacy server may route DELETE here to its generic channel ID handler.
  // Require fresh, read-only signals for both settings and live history before any DELETE.
  if (
    !(await getLiveSettings()) ||
    !supportsLiveHistory(await getProbeHistory('all'))
  ) {
    throw new Error('Live probe API is unavailable')
  }
  const { data } = await api.delete<ResponseBody>(historyPath, {
    ...probeConfig,
    params: { source },
  })
  if (data?.success !== true) throw new Error(data?.message)
  const deleted = (data.data as { deleted?: unknown } | null | undefined)
    ?.deleted
  return typeof deleted === 'number' &&
    Number.isSafeInteger(deleted) &&
    deleted >= 0
    ? deleted
    : undefined
}

export async function listProbeChannels(
  signal?: AbortSignal
): Promise<ProbeChannel[]> {
  const channels = new Map<number, ProbeChannel>()
  const pageSize = 100
  for (let page = 1; ; page++) {
    signal?.throwIfAborted()
    const response = await getChannels({
      p: page,
      page_size: pageSize,
      sort_by: 'id',
      sort_order: 'asc',
    })
    signal?.throwIfAborted()
    if (!response?.success || !Array.isArray(response.data?.items)) {
      throw new Error(response?.message)
    }
    const {
      items,
      total,
      page: returnedPage,
      page_size: actualSize,
    } = response.data
    if (typeof returnedPage === 'number' && returnedPage !== page) {
      throw new Error('Unexpected channel page')
    }
    const size = actualSize > 0 ? actualSize : pageSize
    const previousCount = channels.size
    for (const channel of items) {
      channels.set(channel.id, {
        id: channel.id,
        name: channel.name || `#${channel.id}`,
        status: channel.status,
        models: [
          ...new Set(
            (channel.models ?? '')
              .split(',')
              .map((model) => model.trim())
              .filter(Boolean)
          ),
        ],
        testModel: channel.test_model?.trim() ?? '',
      })
    }
    if (
      typeof total === 'number' ? page * size >= total : items.length < size
    ) {
      if (typeof total === 'number' && channels.size < total) {
        throw new Error('Incomplete channel list')
      }
      break
    }
    if (previousCount === channels.size) {
      throw new Error('Incomplete channel list')
    }
  }
  return [...channels.values()]
}

export type ManualProbeInput = {
  channelId: number
  target_model_id: string
  official_model_id: string
}

export async function runManualProbe(
  input: ManualProbeInput
): Promise<{ success: boolean; result: ProbeResult | null; detail?: string }> {
  const { channelId, ...body } = input
  const { data } = await api.post<ResponseBody>(
    `/api/channel/model_officiality_probe/${channelId}`,
    body,
    probeConfig
  )
  if (typeof data?.success !== 'boolean') throw new Error(data?.message)
  // A failed call may still carry its saved record.
  return {
    success: data.success,
    result: parseProbeResult(data.data),
    detail: data.message,
  }
}

export function manualProbeErrorDetail(error: unknown): string | undefined {
  if (isAxiosError<ResponseBody>(error)) return error.response?.data?.message
  return undefined
}
