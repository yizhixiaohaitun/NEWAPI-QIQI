import assert from 'node:assert/strict'
import { test } from 'node:test'

import { channelSchema } from '../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from './channel-form'

test('creating OpenAI, Claude and Codex channels omits the retired service tier toggle', () => {
  for (const type of [1, 14, 57]) {
    const { channel } = transformFormDataToCreatePayload({
      ...CHANNEL_FORM_DEFAULT_VALUES,
      type,
    })
    assert.ok(channel.settings)
    assert.equal(
      Object.hasOwn(JSON.parse(channel.settings), 'allow_service_tier'),
      false
    )
  }
})

test('editing a legacy channel drops only the retired service tier setting', () => {
  for (const type of [1, 14, 57]) {
    const passthroughSettings =
      type === 14
        ? {
            allow_inference_geo: true,
            allow_speed: true,
            claude_beta_query: true,
          }
        : {
            disable_store: true,
            allow_safety_identifier: true,
            allow_include_obfuscation: true,
          }
    const preservedSettings = {
      ...passthroughSettings,
      future_setting: { enabled: true },
    }
    const channel = channelSchema.parse({
      id: 1,
      type,
      key: '',
      status: 1,
      name: 'Channel',
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      settings: JSON.stringify({
        ...preservedSettings,
        allow_service_tier: true,
      }),
    })

    const form = transformChannelToFormDefaults(channel)
    const payload = transformFormDataToUpdatePayload(form, channel.id)
    assert.ok(payload.settings)
    const settings = JSON.parse(payload.settings)

    assert.equal(Object.hasOwn(settings, 'allow_service_tier'), false)
    for (const [key, value] of Object.entries(preservedSettings)) {
      assert.deepEqual(settings[key], value)
    }
  }
})
