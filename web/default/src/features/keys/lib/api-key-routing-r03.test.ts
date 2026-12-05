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

import type { AxiosResponse } from 'axios'
import type { TFunction } from 'i18next'

import { api } from '@/lib/api'

import { getApiKeyRoutingProviders } from '../api'
import {
  getApiKeyFormDefaultValues,
  getApiKeyFormSchema,
  normalizeRoutingProviderGroups,
} from './api-key-form'

const t = ((key: string) => key) as TFunction
const availableGroups = ['economy', 'standard']
const baseCustomForm = {
  ...getApiKeyFormDefaultValues(false),
  name: 'r03-routing-test',
  routingEnabled: true,
  routingGroups: ['economy'],
}

describe('R03 API key routing group-scoped providers and validation', () => {
  test('normalizeRoutingProviderGroups keeps only concrete selected available groups in stable order', () => {
    assert.deepEqual(
      normalizeRoutingProviderGroups(
        [' standard ', 'economy', 'auto', '', 'retired', 'economy'],
        availableGroups
      ),
      ['economy', 'standard']
    )
    assert.deepEqual(
      normalizeRoutingProviderGroups(
        ['auto', '  ', 'retired'],
        availableGroups
      ),
      []
    )
  })

  test('getApiKeyRoutingProviders scopes requests to selected groups and skips empty group sets', async (context) => {
    const previousAdapter = api.defaults.adapter
    context.after(() => {
      api.defaults.adapter = previousAdapter
    })

    const requestedUrls: string[] = []
    api.defaults.adapter = async (config) => {
      requestedUrls.push(config.url ?? '')
      const response: AxiosResponse = {
        data: { success: true, data: ['economy-provider'] },
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      }
      return response
    }

    assert.deepEqual(await getApiKeyRoutingProviders([]), [])
    assert.deepEqual(await getApiKeyRoutingProviders(['auto', ' ']), [])
    assert.equal(requestedUrls.length, 0)

    assert.deepEqual(await getApiKeyRoutingProviders(['economy']), [
      'economy-provider',
    ])
    assert.equal(
      requestedUrls.at(-1),
      '/api/token/routing/providers?groups=economy'
    )

    const controller = new AbortController()
    assert.deepEqual(
      await getApiKeyRoutingProviders(
        ['economy', 'standard', 'economy'],
        controller.signal
      ),
      ['economy-provider']
    )
    assert.equal(
      requestedUrls.at(-1),
      '/api/token/routing/providers?groups=economy%2Cstandard'
    )

    await getApiKeyRoutingProviders({ scope: 'auto' })
    assert.equal(
      requestedUrls.at(-1),
      '/api/token/routing/providers?scope=auto'
    )
    await getApiKeyRoutingProviders({
      scope: 'auto',
      excludedGroups: ['economy', 'budget', 'economy'],
    })
    assert.equal(
      requestedUrls.at(-1),
      '/api/token/routing/providers?scope=auto&excluded_groups=economy&excluded_groups=budget'
    )
    await getApiKeyRoutingProviders({
      scope: 'auto',
      groups: ['standard', 'economy'],
      excludedGroups: ['economy'],
    })
    assert.equal(
      requestedUrls.at(-1),
      '/api/token/routing/providers?scope=auto&groups=standard%2Ceconomy&excluded_groups=economy'
    )
  })

  test('rejects specific providers that do not belong to the selected groups or when provider options have not loaded', () => {
    const economyGroupSchema = getApiKeyFormSchema(t, availableGroups, [
      'economy-only',
    ])

    // Selecting a provider from another group ('standard-only') when only 'economy' is selected must be rejected.
    const outOfGroupResult = economyGroupSchema.safeParse({
      ...baseCustomForm,
      routingMode: 'specific',
      routingProviders: ['standard-only'],
    })
    assert.equal(outOfGroupResult.success, false)
    assert.deepEqual(outOfGroupResult.error?.issues[0]?.path, [
      'routingProviders',
    ])
    assert.equal(
      outOfGroupResult.error?.issues[0]?.message,
      'Remove providers that are not available in the selected groups.'
    )

    // Once switched to a provider published in the selected group, validation passes.
    const validResult = economyGroupSchema.safeParse({
      ...baseCustomForm,
      routingMode: 'specific',
      routingProviders: ['economy-only'],
    })
    assert.equal(validResult.success, true)

    // When provider options for selected groups are still loading or failed (null), specific mode refuses to save blind config.
    const unloadedProvidersSchema = getApiKeyFormSchema(
      t,
      availableGroups,
      null
    )
    const unloadedSpecific = unloadedProvidersSchema.safeParse({
      ...baseCustomForm,
      routingMode: 'specific',
      routingProviders: ['economy-only'],
    })
    assert.equal(unloadedSpecific.success, false)
    assert.equal(
      unloadedSpecific.error?.issues[0]?.message,
      'Available routing providers have not loaded. Try again or switch to automatic routing.'
    )

    // Automatic mode remains savable even if provider lookup has not loaded.
    const unloadedAuto = unloadedProvidersSchema.safeParse({
      ...baseCustomForm,
      routingMode: 'auto',
      ignoredProviders: ['economy-only'],
    })
    assert.equal(unloadedAuto.success, true)
  })

  test('rejects prioritized and excluded provider overlap case-insensitively', () => {
    const schema = getApiKeyFormSchema(t, availableGroups, ['economy-only'])
    const overlapResult = schema.safeParse({
      ...baseCustomForm,
      routingMode: 'specific',
      routingProviders: ['Economy-Only'],
      ignoredProviders: [' economy-only '],
    })
    assert.equal(overlapResult.success, false)
    assert.deepEqual(overlapResult.error?.issues[0]?.path, ['routingProviders'])
    assert.equal(
      overlapResult.error?.issues[0]?.message,
      'A provider cannot be both prioritized and excluded.'
    )
  })
})
