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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { AxiosError, type AxiosResponse } from 'axios'
import type { TFunction } from 'i18next'

import { api } from '@/lib/api'

import { getApiKeyRoutingProviders } from '../api'
import {
  apiKeyRoutingSchema,
  apiKeySchema,
  type ApiKeyFormData,
} from '../types'
import {
  getApiKeyFormDefaultValues,
  getApiKeyFormSchema,
  transformApiKeyToFormDefaults,
  transformFormDataToPayload,
} from './api-key-form'

const token = {
  id: 1,
  name: 'routing-test',
  key: 'synthetic',
  status: 1,
  remain_quota: 0,
  used_quota: 0,
  unlimited_quota: true,
  expired_time: -1,
  created_time: 1,
  accessed_time: 1,
  model_limits_enabled: false,
}
const t = ((key: string) => key) as TFunction
const availableGroups = ['standard', 'economy']
const schema = getApiKeyFormSchema(t, availableGroups)
const custom = {
  ...getApiKeyFormDefaultValues(false),
  name: 'routing-test',
  routingEnabled: true,
  routingGroups: availableGroups,
}

function wire(
  form: Parameters<typeof transformFormDataToPayload>[0]
): ApiKeyFormData {
  const serialized = JSON.stringify(
    transformFormDataToPayload(schema.parse(form))
  )
  return JSON.parse(serialized)
}

function wireRouting(form: Parameters<typeof transformFormDataToPayload>[0]) {
  const serialized = wire(form).routing
  assert.equal(typeof serialized, 'string')
  return apiKeyRoutingSchema.parse(JSON.parse(serialized ?? ''))
}

describe('API key routing form', () => {
  test('legacy tokens and create defaults keep single/automatic grouping', () => {
    const legacy = transformApiKeyToFormDefaults(
      apiKeySchema.parse({ ...token, group: 'economy' })
    )
    const siteAuto = { ...getApiKeyFormDefaultValues(true), name: token.name }

    assert.equal(legacy.routingEnabled, false)
    assert.equal(wire(legacy).routing, '')
    assert.equal(wire(legacy).group, 'economy')
    assert.equal(wire(legacy).cross_group_retry, false)
    assert.equal(wire(siteAuto).routing, '')
    assert.equal(wire(siteAuto).group, 'auto')
    assert.equal(wire(siteAuto).cross_group_retry, true)
  })

  test('previous routing objects open in automatic mode and keep saved exclusions', () => {
    const routing = {
      groups: availableGroups,
      strategy: 'price',
      ignored_providers: ['existing-provider'],
    }
    const form = transformApiKeyToFormDefaults(
      apiKeySchema.parse({ ...token, routing: JSON.stringify(routing) })
    )

    assert.equal(form.routingEnabled, true)
    assert.deepEqual(wireRouting(form), {
      ...routing,
      mode: 'auto',
      providers: [],
    })
    assert.deepEqual(wireRouting({ ...form, ignoredProviders: [] }), {
      ...routing,
      mode: 'auto',
      providers: [],
      ignored_providers: [],
    })
  })

  test('all automatic preferences work without fetching or selecting any group or provider', () => {
    const automatic = {
      ...getApiKeyFormDefaultValues(false),
      routingEnabled: true,
      name: token.name,
    }
    for (const routingStrategy of [
      'default',
      'price',
      'latency',
      'stability',
      'throughput',
    ] as const) {
      const data = getApiKeyFormSchema(t, null, null).parse({
        ...automatic,
        routingStrategy,
      })
      const route = JSON.parse(transformFormDataToPayload(data).routing ?? '')
      assert.equal(route.strategy, routingStrategy)
      assert.equal(route.mode, 'auto')
      assert.equal('groups' in route, false)
      assert.equal('excluded_groups' in route, false)
    }
  })

  test('automatic exclusions round trip without freezing the group range, and manual mode does not inherit them', () => {
    const original = {
      mode: 'auto',
      strategy: 'throughput',
      excluded_groups: ['economy'],
      providers: [],
      ignored_providers: ['excluded-provider'],
    }
    const form = transformApiKeyToFormDefaults(
      apiKeySchema.parse({ ...token, routing: JSON.stringify(original) })
    )
    assert.deepEqual(wireRouting(form), original)
    assert.deepEqual(form.automaticGroups, [])
    assert.equal(
      schema.safeParse({ ...form, excludedGroups: availableGroups }).error
        ?.issues[0]?.path[0],
      'excludedGroups'
    )
    assert.equal(
      schema.safeParse({ ...form, excludedGroups: ['auto'] }).success,
      false
    )
    assert.equal(
      schema.safeParse({ ...form, excludedGroups: ['unavailable'] }).error
        ?.issues[0]?.path[0],
      'excludedGroups'
    )
    const cleared = wireRouting({ ...form, excludedGroups: [] })
    assert.equal('excluded_groups' in cleared, false)
    const specific = wireRouting({
      ...form,
      routingMode: 'specific',
      routingGroups: ['standard'],
      routingProviders: ['manual'],
    })
    assert.deepEqual(specific.groups, ['standard'])
    assert.equal('excluded_groups' in specific, false)
  })

  test('an old automatic allowlist stays restricted on edit and changes to dynamic scope only when cleared', () => {
    const route = {
      strategy: 'price',
      groups: ['standard'],
      ignored_providers: [],
    }
    const old = transformApiKeyToFormDefaults(
      apiKeySchema.parse({ ...token, routing: JSON.stringify(route) })
    )
    assert.deepEqual(old.automaticGroups, ['standard'])
    const changed = { ...old, routingStrategy: 'throughput' as const }
    assert.deepEqual(wireRouting(changed).groups, ['standard'])
    assert.equal(wireRouting({ ...old, automaticGroups: [] }).strategy, 'price')
    assert.deepEqual(
      wireRouting({ ...changed, automaticGroups: [] }),
      {
        strategy: 'throughput',
        mode: 'auto',
        providers: [],
        ignored_providers: [],
      }
    )
  })

  test('specific provider priority is saved in order and automatic controls do not apply', () => {
    const routing = {
      mode: 'specific',
      groups: ['economy', 'standard'],
      providers: ['second-alphabetically', 'first-alphabetically'],
      strategy: 'default',
      ignored_providers: ['existing-exclusion'],
    }
    const form = transformApiKeyToFormDefaults(
      apiKeySchema.parse({ ...token, routing: JSON.stringify(routing) })
    )
    assert.equal(form.routingMode, 'specific')
    assert.deepEqual(wireRouting(form), routing)
    assert.deepEqual(
      wireRouting({
        ...form,
        routingProviders: ['first-alphabetically', 'second-alphabetically'],
        routingStrategy: 'stability',
        ignoredProviders: [],
      }),
      {
        ...routing,
        providers: ['first-alphabetically', 'second-alphabetically'],
        ignored_providers: [],
      }
    )
    assert.deepEqual(
      wireRouting({ ...form, routingMode: 'auto', routingStrategy: 'latency' }),
      {
        mode: 'auto',
        groups: routing.groups,
        providers: [],
        strategy: 'latency',
        ignored_providers: routing.ignored_providers,
      }
    )
  })

  test('a provider cannot be both prioritized and excluded in specific mode', () => {
    const form = {
      ...custom,
      routingMode: 'specific' as const,
      routingProviders: ['provider-a'],
      ignoredProviders: ['provider-a'],
    }
    assert.equal(
      schema.safeParse(form).error?.issues[0]?.path[0],
      'routingProviders'
    )
    assert.deepEqual(
      wireRouting({ ...form, routingMode: 'auto' }).ignored_providers,
      ['provider-a']
    )
  })

  test('disabling custom routing explicitly clears it and restores legacy flags', () => {
    const payload = wire({
      ...custom,
      routingEnabled: false,
      group: 'auto',
      cross_group_retry: true,
      routingMode: 'specific',
      routingProviders: ['manual-provider'],
    })
    assert.equal(payload.routing, '')
    assert.equal(payload.group, 'auto')
    assert.equal(payload.cross_group_retry, true)
  })

  test('an empty wire value loads as off; malformed stored JSON is not silently discarded', () => {
    const cleared = transformApiKeyToFormDefaults(
      apiKeySchema.parse({ ...token, routing: '' })
    )
    assert.equal(cleared.routingEnabled, false)
    assert.throws(
      () =>
        transformApiKeyToFormDefaults(
          apiKeySchema.parse({ ...token, routing: '{bad json' })
        ),
      SyntaxError
    )
    assert.equal(
      apiKeySchema.safeParse({ ...token, routing: { groups: availableGroups } })
        .success,
      false
    )
  })

  test('specific providers require concrete available groups and at least one provider', () => {
    const groupsWithAuto = getApiKeyFormSchema(t, ['auto', ...availableGroups])
    for (const routingGroups of [[], ['auto'], ['unavailable'], [' ']]) {
      const result = groupsWithAuto.safeParse({
        ...custom,
        routingMode: 'specific',
        routingGroups,
      })
      assert.equal(result.error?.issues[0]?.path[0], 'routingGroups')
    }
    assert.equal(
      getApiKeyFormSchema(t).safeParse({ ...custom, routingMode: 'specific' })
        .error?.issues[0]?.path[0],
      'routingGroups'
    )
    const result = schema.safeParse({
      ...custom,
      routingMode: 'specific',
      routingProviders: [],
    })
    assert.equal(result.error?.issues[0]?.path[0], 'routingProviders')
  })
})

describe('API key routing provider lookup', () => {
  test('uses the authenticated GET and accepts an empty list, but rejects failed lookups', async (context) => {
    const previousAdapter = api.defaults.adapter
    context.after(() => {
      api.defaults.adapter = previousAdapter
    })
    let body: unknown = { success: true, data: ['provider-a'] }
    let status = 200
    api.defaults.adapter = async (config) => {
      assert.equal(config.url, '/api/token/routing/providers')
      assert.equal(config.method, 'get')
      assert.equal(config.withCredentials, true)
      const response: AxiosResponse = {
        data: body,
        status,
        statusText: '',
        headers: {},
        config,
      }
      if (status >= 400) {
        throw new AxiosError(
          'Lookup failed',
          undefined,
          config,
          undefined,
          response
        )
      }
      return response
    }

    assert.deepEqual(await getApiKeyRoutingProviders(), ['provider-a'])
    body = { success: true, data: [] }
    assert.deepEqual(await getApiKeyRoutingProviders(), [])
    body = { success: false, message: 'Unavailable' }
    await assert.rejects(getApiKeyRoutingProviders(), {
      message: 'Unavailable',
    })
    body = { success: true, data: [17] }
    await assert.rejects(getApiKeyRoutingProviders(), {
      message: 'Could not load routing providers',
    })
    // The global query handler must not redirect away from the editor on a lookup 500.
    status = 500
    await assert.rejects(
      getApiKeyRoutingProviders(),
      (error) =>
        error instanceof Error &&
        !(error instanceof AxiosError) &&
        error.cause instanceof AxiosError
    )
  })
})
