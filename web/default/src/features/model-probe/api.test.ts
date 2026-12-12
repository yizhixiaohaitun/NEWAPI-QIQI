/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import assert from 'node:assert/strict'
import { test } from 'node:test'

import type { AxiosAdapter, InternalAxiosRequestConfig } from 'axios'

import { api } from '@/lib/api'

import {
  clearProbeHistory,
  getLiveSettings,
  getProbeHistory,
  listProbeChannels,
  runManualProbe,
  saveLiveSettings,
} from './api'
import { defaultLiveSettings } from './live-probe'

async function withFixture(
  reply: (request: InternalAxiosRequestConfig) => unknown,
  run: () => Promise<void>
) {
  const original = api.defaults.adapter
  const adapter: AxiosAdapter = async (config) => ({
    data: reply(config),
    status: 200,
    statusText: 'OK',
    headers: {},
    config,
  })
  api.defaults.adapter = adapter
  try {
    await run()
  } finally {
    api.defaults.adapter = original
  }
}

test('uses the history and settings HTTP contracts without inventing missing summary values', async () => {
  const paths: string[] = []
  await withFixture(
    (request) => {
      paths.push(`${request.method} ${request.url}`)
      if (request.method === 'put') {
        assert.deepEqual(JSON.parse(request.data), defaultLiveSettings)
        return { success: true, data: JSON.parse(request.data) }
      }
      if (request.url?.endsWith('/settings')) {
        return { success: true, data: defaultLiveSettings }
      }
      assert.deepEqual(request.params, { limit: 50, source: 'active' })
      return {
        success: true,
        data: { results: [], summary: { total_checked: 24 } },
      }
    },
    async () => {
      assert.deepEqual(await getLiveSettings(), defaultLiveSettings)
      assert.deepEqual(
        await saveLiveSettings(defaultLiveSettings),
        defaultLiveSettings
      )
      assert.deepEqual(await getProbeHistory('active'), {
        results: [],
        summary: { total_checked: 24 },
      })
    }
  )
  assert.deepEqual(paths, [
    'get /api/channel/model_probe/settings',
    'put /api/channel/model_probe/settings',
    'get /api/channel/model_probe',
  ])
})

test('never uses a legacy destructive route to check support, and passes only the confirmed source', async () => {
  const methods: string[] = []
  let currentHistory = false
  await withFixture(
    (request) => {
      methods.push(request.method ?? '')
      if (request.url?.endsWith('/settings')) {
        return { success: true, data: defaultLiveSettings }
      }
      if (request.method === 'delete') {
        assert.deepEqual(request.params, { source: 'live' })
        return { success: true, data: { deleted: 5 } }
      }
      return {
        success: true,
        data: currentHistory
          ? { results: [], summary: { total_checked: 0 } }
          : { results: [] },
      }
    },
    async () => {
      await assert.rejects(clearProbeHistory('all'))
      assert.deepEqual(methods, ['get', 'get'])
      currentHistory = true
      assert.equal(await clearProbeHistory('live'), 5)
      assert.deepEqual(methods, ['get', 'get', 'get', 'get', 'delete'])
    }
  )
})

test('requests subsequent channel pages and normalizes model lists', async () => {
  const requests: number[] = []
  await withFixture(
    (request) => {
      assert.equal(request.url, '/api/channel')
      const { p, page_size, sort_by, sort_order } = request.params
      assert.equal(page_size, 100)
      assert.equal(sort_by, 'id')
      assert.equal(sort_order, 'asc')
      requests.push(p)
      const items = Array.from({ length: p === 1 ? 100 : 1 }, (_, index) => ({
        id: (p - 1) * 100 + index + 1,
        name: 'channel',
        status: 1,
        models: ' model-a,model-b, model-a, ',
        test_model: ' model-b ',
      }))
      return {
        success: true,
        data: { items, page: p, page_size: 100, total: 101 },
      }
    },
    async () => {
      const channels = await listProbeChannels()
      assert.deepEqual(requests, [1, 2])
      assert.equal(channels.length, 101)
      assert.equal(channels[100].id, 101)
      assert.deepEqual(channels[100].models, ['model-a', 'model-b'])
      assert.equal(channels[100].testModel, 'model-b')
    }
  )
})

test('retains saved manual failure details without changing or reissuing the probe request', async () => {
  let calls = 0
  await withFixture(
    (request) => {
      calls++
      assert.equal(request.method, 'post')
      assert.equal(request.url, '/api/channel/model_officiality_probe/17')
      assert.deepEqual(JSON.parse(request.data), {
        target_model_id: 'custom-a',
        official_model_id: 'model-a',
      })
      return {
        success: false,
        message: 'fixture error',
        data: { id: 7, request_model: 'custom-a', error: 'fixture error' },
      }
    },
    async () => {
      const outcome = await runManualProbe({
        channelId: 17,
        target_model_id: 'custom-a',
        official_model_id: 'model-a',
      })
      assert.equal(calls, 1)
      assert.equal(outcome.success, false)
      assert.equal(outcome.result?.id, 7)
      assert.equal(outcome.result?.error, 'fixture error')
      assert.equal(outcome.detail, 'fixture error')
    }
  )
})
