/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { createInstance } from 'i18next'

import {
  applyLivePreset,
  channelPolicy,
  defaultLiveSettings,
  equalLiveSettings,
  estimateLiveProbe,
  filterProbeChannels,
  matchingLivePreset,
  previewActionKeys,
  resetChannelPolicy,
  turnOffAllChannelPolicies,
  updateChannelPolicies,
  validNumericSetting,
  type PreviewInput,
} from './live-probe'
import { registerModelProbeI18n } from './model-probe-i18n'
import {
  parseLiveSettings,
  parseProbeHistory,
  serializeLiveSettings,
  supportsLiveHistory,
} from './payloads'
import {
  countRecentLiveRecords,
  recordDisposition,
  recordTokenDeviation,
  visibleProbeRecords,
} from './records'
import type { ProbeChannel } from './types'

const standard = applyLivePreset(defaultLiveSettings, 'standard')
const defaultRequest: PreviewInput = {
  expected: 1000,
  actual: 2000,
  stream: false,
  media: false,
}

function preview(update: Partial<PreviewInput>) {
  return estimateLiveProbe(standard, { ...defaultRequest, ...update })
}

describe('live input comparison', () => {
  const boundaries = [
    [1000, 1299, false, true, 'pass'],
    [1000, 1300, false, true, 'pass'],
    [1000, 1301, true, true, 'retried'],
    [500, 699, true, false, 'pass'],
    [500, 700, true, true, 'retried'],
    [400, 590, true, false, 'pass'],
  ] as const
  for (const [expected, actual, percent, minimum, action] of boundaries) {
    test(`30% / 200 tokens: ${expected} → ${actual} should be ${action}`, () => {
      const result = preview({ expected, actual })
      assert.equal(result.meetsPercent, percent)
      assert.equal(result.meetsMinimum, minimum)
      assert.equal(result.action, action)
      assert.equal(result.notify, action === 'retried')
    })
  }

  test('reports signed deviations but does not enforce on under-reporting or missing usage', () => {
    assert.equal(preview({ actual: 400 }).percent, -60)
    assert.equal(preview({ actual: 400 }).action, 'pass')
    assert.equal(preview({ expected: 0 }).action, 'unavailable')
    assert.equal(preview({ actual: 0 }).action, 'unavailable')
    assert.equal(preview({ actual: Number.NaN }).action, 'unavailable')
  })

  test('media follows the protection switch; web search remains protected', () => {
    const media = { ...defaultRequest, media: true, stream: true }
    assert.equal(estimateLiveProbe(standard, media).action, 'media_alert_only')
    assert.equal(estimateLiveProbe(standard, media).notify, true)
    assert.equal(estimateLiveProbe(standard, media).rewrittenTokens, null)
    const withoutMediaProtection = { ...standard, skip_enforce_on_media: false }
    assert.equal(
      estimateLiveProbe(withoutMediaProtection, media).action,
      'stream_rewritten'
    )
    assert.equal(
      estimateLiveProbe(withoutMediaProtection, {
        ...media,
        media: false,
        search: true,
      }).action,
      'media_alert_only'
    )
  })

  test('uses channel switches independently and respects the master switch', () => {
    assert.equal(preview({ channelId: 7 }).action, 'unmonitored')
    const scoped = updateChannelPolicies(standard, [7], {
      enforce_enabled: true,
    })
    const request = { ...defaultRequest, channelId: 7 }
    assert.equal(estimateLiveProbe(scoped, request).action, 'retried')
    assert.equal(estimateLiveProbe(scoped, request).notify, false)
    assert.equal(
      estimateLiveProbe({ ...scoped, enabled: false }, request).action,
      'unmonitored'
    )
    const observe = updateChannelPolicies(scoped, [7], {
      enforce_enabled: false,
      alert_enabled: true,
    })
    assert.equal(estimateLiveProbe(observe, request).action, 'alert_only')
    assert.equal(estimateLiveProbe(observe, request).notify, true)
  })

  test('uses different Chinese copy for retry and streaming rewrite with synchronized billing', async () => {
    const i18n = createInstance()
    await i18n.init({ lng: 'zhCN', fallbackLng: 'en', resources: {} })
    registerModelProbeI18n(i18n)
    const nonStream = preview({ stream: false })
    const stream = preview({ stream: true })
    assert.equal(nonStream.action, 'retried')
    assert.equal(nonStream.rewrittenTokens, null)
    assert.match(
      i18n.t(previewActionKeys[nonStream.action]),
      /换渠道重试.*返回错误/
    )
    assert.equal(stream.action, 'stream_rewritten')
    assert.equal(stream.rewrittenTokens, 1000)
    assert.match(
      i18n.t(previewActionKeys[stream.action], { tokens: '1,000' }),
      /改为 1,000.*账单也按 1,000/
    )
    assert.equal(i18n.getFixedT('zh')('modelProbe.title'), '模型抽检')
    assert.equal(i18n.getFixedT('en')('modelProbe.title'), 'Model Probe')
  })
})

describe('settings presets and channel policy drafts', () => {
  const channels: ProbeChannel[] = [
    {
      id: 17,
      name: '北区',
      models: ['special-large'],
      testModel: '',
      status: 1,
    },
    { id: 92, name: 'South', models: ['gpt-4.1'], testModel: '', status: 1 },
    {
      id: 130,
      name: '备用',
      models: ['special-small'],
      testModel: '',
      status: 2,
    },
  ]

  test('applies and matches all three presets without overwriting scope, guard rails or channel policy', () => {
    const initial = updateChannelPolicies(
      {
        ...defaultLiveSettings,
        scope: 'all_channels',
        skip_enforce_on_media: false,
        notify_cooldown_minutes: 90,
      },
      [17],
      { alert_enabled: false }
    )
    const examples = [
      ['observe', 30, 200, false],
      ['standard', 30, 200, true],
      ['strict', 20, 100, true],
    ] as const
    for (const [name, threshold, minimum, enforce] of examples) {
      const config = applyLivePreset(initial, name)
      assert.equal(matchingLivePreset(config), name)
      assert.equal(config.enabled, true)
      assert.equal(config.default_alert_enabled, true)
      assert.equal(config.default_enforce_enabled, enforce)
      assert.equal(config.threshold_percent, threshold)
      assert.equal(config.min_delta_tokens, minimum)
      assert.equal(config.scope, 'all_channels')
      assert.equal(config.skip_enforce_on_media, false)
      assert.equal(config.notify_cooldown_minutes, 90)
      assert.deepEqual(config.channel_policies, initial.channel_policies)
    }
    assert.equal(matchingLivePreset(defaultLiveSettings), undefined)
    assert.equal(
      matchingLivePreset({ ...standard, threshold_percent: 31 }),
      undefined
    )
  })

  test('validates backend integer bounds, falls back on old fields and keeps real false values', () => {
    assert.equal(validNumericSetting('threshold_percent', 30.5), false)
    assert.equal(validNumericSetting('threshold_percent', 500), true)
    assert.equal(validNumericSetting('min_delta_tokens', 100_001), false)
    assert.equal(validNumericSetting('notify_cooldown_minutes', 1_440), true)
    assert.equal(parseLiveSettings({}), null)
    const parsed = parseLiveSettings({
      enabled: false,
      scope: 'selected_channels',
      threshold_percent: -1,
      skip_enforce_on_media: false,
      default_alert_enabled: false,
    })
    assert.deepEqual(parsed, {
      ...defaultLiveSettings,
      skip_enforce_on_media: false,
      default_alert_enabled: false,
    })
  })

  test('filters by name, ID, model and draft flags; bulk operations only modify matching channels', () => {
    assert.deepEqual(
      filterProbeChannels(channels, standard, '#130', 'all').map(
        ({ id }) => id
      ),
      [130]
    )
    assert.deepEqual(
      filterProbeChannels(channels, standard, '  SOUTH ', 'all').map(
        ({ id }) => id
      ),
      [92]
    )
    const ids = filterProbeChannels(channels, standard, 'Special-', 'all').map(
      ({ id }) => id
    )
    assert.deepEqual(ids, [17, 130])
    const alerts = updateChannelPolicies(standard, ids, { alert_enabled: true })
    const updated = updateChannelPolicies(alerts, [130], {
      enforce_enabled: true,
    })
    assert.deepEqual(
      filterProbeChannels(channels, updated, '', 'monitoring').map(
        ({ id }) => id
      ),
      [17, 130]
    )
    assert.deepEqual(
      filterProbeChannels(channels, updated, '', 'enforcing').map(
        ({ id }) => id
      ),
      [130]
    )
    const stored = serializeLiveSettings(updated)
    assert.deepEqual(stored.channel_policies, {
      '17': { alert_enabled: true, enforce_enabled: false },
      '130': { alert_enabled: true, enforce_enabled: true },
    })
    const parsed = parseLiveSettings(structuredClone(stored))
    assert.ok(parsed)
    assert.ok(equalLiveSettings(updated, parsed))
  })

  test('preserves explicit false overrides and clears both overrides and defaults with all-off', () => {
    const shared = { ...standard, scope: 'all_channels' } as const
    const overridden = updateChannelPolicies(shared, [17], {
      alert_enabled: false,
      enforce_enabled: false,
    })
    assert.deepEqual(serializeLiveSettings(overridden).channel_policies, {
      '17': { alert_enabled: false, enforce_enabled: false },
    })
    assert.equal(channelPolicy(overridden, 17).enforce_enabled, false)
    assert.equal(channelPolicy(overridden, 92).enforce_enabled, true)
    assert.equal(
      channelPolicy(resetChannelPolicy(overridden, 17), 17).enforce_enabled,
      true
    )
    const cleared = turnOffAllChannelPolicies(overridden)
    assert.deepEqual(cleared.channel_policies, {})
    assert.equal(cleared.enabled, true)
    assert.equal(channelPolicy(cleared, 92).alert_enabled, false)
    assert.equal(channelPolicy(cleared, 92).enforce_enabled, false)
  })
})

describe('history compatibility', () => {
  test('classifies old source-less rows as manual and does not replace absent counts with zero', () => {
    const history = parseProbeHistory({
      results: [{ id: 1, expected_tokens: null, actual_tokens: 0 }],
    })
    assert.ok(history)
    assert.equal(history.summary, undefined)
    assert.equal(supportsLiveHistory(history), false)
    assert.deepEqual(visibleProbeRecords(history.results, 'live'), [])
    assert.equal(
      visibleProbeRecords(history.results, 'active')[0].actual_tokens,
      0
    )
    const next = parseProbeHistory({
      results: [],
      summary: { total_checked: 0 },
    })
    assert.ok(next)
    assert.deepEqual(next.summary, { total_checked: 0 })
    assert.equal(supportsLiveHistory(next), true)
  })

  test('ranks live anomalies before other rows and trusts recorded actions and rewrite values', () => {
    const history = parseProbeHistory({
      results: [
        { id: 3, created_at: 30, source: 'live', conclusion: 'passed' },
        { id: 2, created_at: 20, conclusion: 'failed' },
        {
          id: 1,
          created_at: 10,
          source: 'live',
          is_stream: true,
          action_taken: 'stream_rewritten',
          expected_tokens: 50,
          actual_tokens: 100,
          rewritten_tokens: 0,
        },
      ],
    })
    assert.ok(history)
    const [first] = visibleProbeRecords(history.results, 'all')
    assert.equal(first.id, 1)
    assert.equal(first.rewritten_tokens, 0)
    assert.equal(recordDisposition(first), 'stream_rewritten')
    assert.deepEqual(recordTokenDeviation(first), { delta: 50, percent: 100 })
    assert.deepEqual(
      visibleProbeRecords(history.results, 'live').map(({ id }) => id),
      [1, 3]
    )
    assert.deepEqual(countRecentLiveRecords(history.results), {
      live_anomaly_count: 1,
      retried_count: 0,
      rewritten_count: 1,
    })
  })
})
