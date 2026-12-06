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
import Module from 'node:module'
import { describe, test } from 'node:test'

import { AxiosError, type AxiosResponse } from 'axios'
import i18n, { type TFunction } from 'i18next'
import * as React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { FormProvider, useForm, type UseFormReturn } from 'react-hook-form'
import { initReactI18next } from 'react-i18next'
import * as jsxRuntime from 'react/jsx-runtime'

import type { Option } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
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
  normalizeRoutingProviderGroups,
  transformApiKeyToFormDefaults,
  transformFormDataToPayload,
  transformFormDataToUpdatePayload,
  type ApiKeyFormValues,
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
  test('saving routing or ordinary settings does not carry quota fields', () => {
    for (const unlimited of [false, true]) {
      const snapshot = apiKeySchema.parse({
        ...token,
        remain_quota: 100007,
        unlimited_quota: unlimited,
      })
      const form = transformApiKeyToFormDefaults(snapshot)
      for (const routingEnabled of [false, true]) {
        const update = transformFormDataToUpdatePayload(
          { ...form, routingEnabled, routingStrategy: 'price' },
          snapshot
        )
        assert.equal(update.id, snapshot.id)
        assert.equal(Boolean(update.routing), routingEnabled)
        assert.equal('remain_quota' in update, false)
        assert.equal('unlimited_quota' in update, false)
        assert.equal('quota_update' in update, false)
      }
    }
  })

  test('intentional quota changes carry the raw snapshot and only changed fields', () => {
    const snapshot = apiKeySchema.parse({ ...token, remain_quota: 100007, unlimited_quota: false })
    const form = transformApiKeyToFormDefaults(snapshot)
    const next = { ...form, remain_quota_dollars: 2 }
    assert.deepEqual(transformFormDataToUpdatePayload(next, snapshot).quota_update, {
      expected_remain_quota: 100007,
      expected_unlimited_quota: false,
      remain_quota: transformFormDataToPayload(next).remain_quota,
    })
    assert.deepEqual(transformFormDataToUpdatePayload({ ...form, unlimited_quota: true }, snapshot).quota_update, {
      expected_remain_quota: 100007,
      expected_unlimited_quota: false,
      unlimited_quota: true,
    })
    const unlimited = { ...snapshot, unlimited_quota: true }
    assert.deepEqual(transformFormDataToUpdatePayload({ ...form, remain_quota_dollars: 0 }, unlimited).quota_update, {
      expected_remain_quota: 100007,
      expected_unlimited_quota: true,
      remain_quota: 0,
      unlimited_quota: false,
    })
  })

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

if (!i18n.isInitialized) {
  void i18n.use(initReactI18next).init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} } },
  })
}

const moduleLoader = Module as typeof Module & {
  _load: (request: string, parent: unknown, isMain: boolean) => unknown
}
const previousModuleLoad = moduleLoader._load
moduleLoader._load = (request, parent, isMain) => {
  if (request === '@hugeicons/core-free-icons') {
    return {}
  }
  return previousModuleLoad(request, parent, isMain)
}
const routingFieldsModulePromise = import(
  '../components/api-key-routing-fields'
)

type CapturedPicker = {
  options: Option[]
  selected: string[]
  onChange: (groups: string[]) => void
}

async function createRoutingFieldsHarness(
  initialValues: ApiKeyFormValues,
  groups: readonly string[] = ['standard', 'economy', 'vip']
) {
  ;(globalThis as { React?: typeof React }).React = React
  const { ApiKeyRoutingFields } = await routingFieldsModulePromise
  const groupOptions: Option[] = groups.map((value) => ({
    value,
    label: value,
  }))
  const harnessSchema = getApiKeyFormSchema(t, groups, ['provider-a'])
  let formRef: UseFormReturn<ApiKeyFormValues> | null = null
  const radios = new Map<string, { checked: boolean; onChange: () => void }>()
  const pickers = new Map<string, CapturedPicker>()
  let releaseAllGroupsOnClick: (() => void) | null = null

  function Root() {
    const form = useForm<ApiKeyFormValues>({
      defaultValues: initialValues,
    })
    form.control._state.mount = true
    formRef = form
    const values = form.getValues()
    const selectedProviderGroups = normalizeRoutingProviderGroups(
      values.routingGroups ?? [],
      groups
    )
    const providerGroupsReady =
      values.routingMode === 'auto' || selectedProviderGroups.length > 0

    const Provider = FormProvider as React.ComponentType<
      UseFormReturn<ApiKeyFormValues>
    >
    return React.createElement(
      Provider,
      form,
      React.createElement(ApiKeyRoutingFields, {
        groupOptions,
        groupsLoading: false,
        groupsUnavailable: false,
        retryGroups: () => {},
        providers: ['provider-a', 'provider-b'],
        providersLoading: false,
        providersUnavailable: false,
        providersLoaded: true,
        providerGroupsReady,
        retryProviders: () => {},
      })
    )
  }

  function render() {
    radios.clear()
    pickers.clear()
    releaseAllGroupsOnClick = null
    let currentFieldName: string | null = null

    const origCreateElement = React.createElement
    const runtime = jsxRuntime as {
      jsx: typeof jsxRuntime.jsx
      jsxs: typeof jsxRuntime.jsxs
    }
    const origJsx = runtime.jsx
    const origJsxs = runtime.jsxs

    function interceptElement(
      type: unknown,
      rawProps: Record<string, unknown> | null | undefined,
      childrenArgs: unknown[]
    ): {
      nextType: unknown
      nextProps: Record<string, unknown> | null | undefined
    } {
      if (!rawProps) return { nextType: type, nextProps: rawProps }
      let props = rawProps
      if (
        typeof props.name === 'string' &&
        typeof props.render === 'function'
      ) {
        const fieldName = props.name
        const origRender = props.render as (arg: unknown) => unknown
        props = {
          ...props,
          render: (arg: unknown) => {
            const prev = currentFieldName
            currentFieldName = fieldName
            try {
              return origRender(arg)
            } finally {
              currentFieldName = prev
            }
          },
        }
      }
      if (
        type === 'input' &&
        props.type === 'radio' &&
        typeof props.value === 'string' &&
        typeof props.onChange === 'function'
      ) {
        radios.set(props.value, {
          checked: Boolean(props.checked),
          onChange: props.onChange as () => void,
        })
      }
      if (
        typeof type === 'function' &&
        type.name === 'MultiSelect' &&
        currentFieldName &&
        Array.isArray(props.options) &&
        Array.isArray(props.selected) &&
        typeof props.onChange === 'function'
      ) {
        pickers.set(currentFieldName, {
          options: props.options as Option[],
          selected: props.selected as string[],
          onChange: props.onChange as (values: string[]) => void,
        })
        return { nextType: 'div', nextProps: {} }
      }
      if (type === Button && typeof props.onClick === 'function') {
        const text =
          childrenArgs.length > 0 ? childrenArgs[0] : props.children
        if (text === 'Use all available groups') {
          releaseAllGroupsOnClick = props.onClick as () => void
        }
      }
      return { nextType: type, nextProps: props }
    }

    ;(React as { createElement: typeof React.createElement }).createElement = ((
      type: unknown,
      props: Record<string, unknown> | null | undefined,
      ...children: unknown[]
    ) => {
      const { nextType, nextProps } = interceptElement(type, props, children)
      return origCreateElement(
        nextType as React.ElementType,
        nextProps,
        ...(children as React.ReactNode[])
      )
    }) as typeof React.createElement

    runtime.jsx = ((
      type: unknown,
      props: Record<string, unknown> | null | undefined,
      key?: React.Key
    ) => {
      const { nextType, nextProps } = interceptElement(type, props, [])
      return origJsx(nextType as React.ElementType, nextProps, key)
    }) as typeof jsxRuntime.jsx

    runtime.jsxs = ((
      type: unknown,
      props: Record<string, unknown> | null | undefined,
      key?: React.Key
    ) => {
      const { nextType, nextProps } = interceptElement(type, props, [])
      return origJsxs(nextType as React.ElementType, nextProps, key)
    }) as typeof jsxRuntime.jsxs

    try {
      renderToStaticMarkup(origCreateElement(Root))
    } finally {
      ;(React as { createElement: typeof React.createElement }).createElement =
        origCreateElement
      runtime.jsx = origJsx
      runtime.jsxs = origJsxs
    }
  }

  render()

  function getValues(): ApiKeyFormValues {
    assert.ok(formRef)
    return structuredClone(formRef.getValues())
  }

  function stepRender() {
    initialValues = getValues()
    render()
  }

  return {
    getValues,
    selectChoice(choice: string) {
      const radio = radios.get(choice)
      assert.ok(radio, `Missing radio choice: ${choice}`)
      radio.onChange()
      stepRender()
    },
    getPicker(
      name:
        | 'routingGroups'
        | 'automaticGroups'
        | 'excludedGroups'
        | 'routingProviders'
        | 'ignoredProviders'
    ) {
      return pickers.get(name)
    },
    setPickerGroups(
      name:
        | 'routingGroups'
        | 'automaticGroups'
        | 'excludedGroups'
        | 'routingProviders'
        | 'ignoredProviders',
      nextValues: string[]
    ) {
      const picker = pickers.get(name)
      assert.ok(picker, `Missing picker: ${name}`)
      picker.onChange(nextValues)
      stepRender()
    },
    hasUseAllAvailableGroupsButton() {
      return releaseAllGroupsOnClick != null
    },
    clickUseAllAvailableGroups() {
      assert.ok(
        releaseAllGroupsOnClick,
        'Expected "Use all available groups" button to be rendered'
      )
      releaseAllGroupsOnClick()
      stepRender()
    },
    serializeRouting() {
      const parsed = harnessSchema.parse(getValues())
      const rawPayload = JSON.stringify(transformFormDataToPayload(parsed))
      const payload = JSON.parse(rawPayload) as ApiKeyFormData
      if (!payload.routing) return null
      return JSON.parse(payload.routing) as Record<string, unknown>
    },
    async loadProviderOptions() {
      const values = getValues()
      if (!values.routingEnabled) return []
      return getApiKeyRoutingProviders(
        values.routingMode === 'auto'
          ? {
              scope: 'auto',
              groups: values.automaticGroups,
              excludedGroups: values.excludedGroups,
            }
          : normalizeRoutingProviderGroups(values.routingGroups, groups)
      )
    },
  }
}

describe('KR-F6 API key routing component callback and serialization regressions', () => {
  test('new or dynamic all-group keys temporarily visiting specific mode with draft group A do not treat A as a saved automatic allowlist', async (context) => {
    const previousAdapter = api.defaults.adapter
    context.after(() => {
      api.defaults.adapter = previousAdapter
    })
    const requestedUrls: string[] = []
    api.defaults.adapter = async (config) => {
      requestedUrls.push(config.url ?? '')
      return {
        data: { success: true, data: ['provider-a'] },
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      } satisfies AxiosResponse
    }

    const allGroups = ['standard', 'economy', 'vip']
    const dynamicCandidates: {
      label: string
      initial: ApiKeyFormValues
      expectedExcluded: string[]
    }[] = [
      {
        label: 'new key (default single group)',
        initial: {
          ...getApiKeyFormDefaultValues(false),
          name: 'new-key',
        },
        expectedExcluded: [],
      },
      {
        label: 'new key (site auto group)',
        initial: {
          ...getApiKeyFormDefaultValues(true),
          name: 'new-auto-key',
        },
        expectedExcluded: [],
      },
      {
        label: 'saved dynamic all-group automatic routing key',
        initial: transformApiKeyToFormDefaults(
          apiKeySchema.parse({
            ...token,
            routing: JSON.stringify({
              mode: 'auto',
              strategy: 'default',
              excluded_groups: ['vip'],
              providers: [],
              ignored_providers: [],
            }),
          })
        ),
        expectedExcluded: ['vip'],
      },
      {
        label: 'saved legacy auto-group key without custom routing',
        initial: transformApiKeyToFormDefaults(
          apiKeySchema.parse({
            ...token,
            group: 'auto',
            cross_group_retry: true,
            routing: '',
          })
        ),
        expectedExcluded: [],
      },
    ]

    for (const candidate of dynamicCandidates) {
      const ui = await createRoutingFieldsHarness(candidate.initial, allGroups)

      // 1. Temporarily switch to specific providers and pick draft group 'economy' (A) without saving.
      ui.selectChoice('specific')
      ui.setPickerGroups('routingGroups', ['economy'])
      ui.setPickerGroups('routingProviders', ['provider-a'])
      await ui.loadProviderOptions()
      assert.equal(
        requestedUrls.at(-1),
        '/api/token/routing/providers?groups=economy',
        candidate.label
      )

      // 2. Click every automatic strategy; draft group 'economy' must never become automaticGroups.
      for (const strategy of [
        'default',
        'price',
        'latency',
        'stability',
        'throughput',
      ] as const) {
        ui.selectChoice(strategy)
        assert.deepEqual(
          ui.getValues().automaticGroups,
          [],
          `${candidate.label} (${strategy})`
        )
        assert.equal(ui.getPicker('automaticGroups'), undefined)
        assert.equal(ui.hasUseAllAvailableGroupsButton(), false)
        assert.deepEqual(
          ui.getPicker('excludedGroups')?.options.map((o) => o.value),
          allGroups
        )
        assert.deepEqual(
          ui.getValues().excludedGroups,
          candidate.expectedExcluded
        )

        await ui.loadProviderOptions()
        const expectedQuery =
          candidate.expectedExcluded.length > 0
            ? `/api/token/routing/providers?scope=auto&excluded_groups=${candidate.expectedExcluded[0]}`
            : '/api/token/routing/providers?scope=auto'
        assert.equal(requestedUrls.at(-1), expectedQuery)

        const serialized = ui.serializeRouting()
        assert.ok(serialized)
        assert.equal('groups' in serialized, false)
        assert.equal(serialized.mode, 'auto')
        assert.equal(serialized.strategy, strategy)
      }

      // 3. Excluding draft group 'economy' in auto mode must remain valid and omit groups.
      ui.setPickerGroups('excludedGroups', ['economy'])
      await ui.loadProviderOptions()
      assert.equal(
        requestedUrls.at(-1),
        '/api/token/routing/providers?scope=auto&excluded_groups=economy'
      )
      const withExclusion = ui.serializeRouting()
      assert.ok(withExclusion)
      assert.equal('groups' in withExclusion, false)
      assert.deepEqual(withExclusion.excluded_groups, ['economy'])
    }
  })

  test('persisted automatic allowlists and persisted single/multi-group specific keys preserve their saved scope in auto mode until explicitly released, and never silently restore it on later mode switches', async (context) => {
    const previousAdapter = api.defaults.adapter
    context.after(() => {
      api.defaults.adapter = previousAdapter
    })
    const requestedUrls: string[] = []
    api.defaults.adapter = async (config) => {
      requestedUrls.push(config.url ?? '')
      return {
        data: { success: true, data: ['provider-a'] },
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      } satisfies AxiosResponse
    }

    const allGroups = ['standard', 'economy', 'vip']
    const persistedScopedKeys: {
      label: string
      routing: Record<string, unknown>
      savedGroups: string[]
    }[] = [
      {
        label: 'persisted automatic allowlist',
        routing: {
          mode: 'auto',
          groups: ['economy', 'standard'],
          strategy: 'default',
          providers: [],
          ignored_providers: [],
        },
        savedGroups: ['economy', 'standard'],
      },
      {
        label: 'persisted single-group specific provider key',
        routing: {
          mode: 'specific',
          groups: ['economy'],
          providers: ['provider-a'],
          strategy: 'default',
          ignored_providers: [],
        },
        savedGroups: ['economy'],
      },
      {
        label: 'persisted multi-group specific provider key',
        routing: {
          mode: 'specific',
          groups: ['economy', 'standard'],
          providers: ['provider-a'],
          strategy: 'default',
          ignored_providers: ['provider-b'],
        },
        savedGroups: ['economy', 'standard'],
      },
    ]

    for (const item of persistedScopedKeys) {
      const initial = transformApiKeyToFormDefaults(
        apiKeySchema.parse({
          ...token,
          routing: JSON.stringify(item.routing),
        })
      )
      const ui = await createRoutingFieldsHarness(initial, allGroups)

      // Even if the user edits draft routingGroups in specific mode before switching to auto,
      // switching to auto must preserve the persisted effective group range.
      ui.selectChoice('specific')
      ui.setPickerGroups('routingGroups', ['vip'])
      ui.selectChoice('latency')

      assert.deepEqual(
        ui.getValues().automaticGroups,
        item.savedGroups,
        item.label
      )
      assert.equal(ui.hasUseAllAvailableGroupsButton(), true, item.label)
      assert.deepEqual(
        ui
          .getPicker('excludedGroups')
          ?.options.map((o) => o.value)
          .sort(),
        [...item.savedGroups].sort(),
        item.label
      )

      await ui.loadProviderOptions()
      assert.equal(
        requestedUrls.at(-1),
        `/api/token/routing/providers?scope=auto&groups=${encodeURIComponent(item.savedGroups.join(','))}`,
        item.label
      )
      const preservedPayload = ui.serializeRouting()
      assert.ok(preservedPayload)
      assert.deepEqual(preservedPayload.groups, item.savedGroups, item.label)
      assert.equal(preservedPayload.mode, 'auto')
      assert.equal(preservedPayload.strategy, 'latency')

      // Narrowing automaticGroups via its picker drops out-of-scope exclusions;
      // attempting to clear automaticGroups via MultiSelect without the explicit button is ignored.
      if (item.savedGroups.length > 1) {
        ui.setPickerGroups('excludedGroups', ['economy'])
        ui.setPickerGroups('automaticGroups', ['standard'])
        assert.deepEqual(ui.getValues().automaticGroups, ['standard'])
        assert.deepEqual(ui.getValues().excludedGroups, [])
      }
      ui.setPickerGroups('automaticGroups', [])
      assert.equal(ui.getValues().automaticGroups.length > 0, true)

      // Explicitly clicking "Use all available groups" releases the saved scope.
      ui.clickUseAllAvailableGroups()
      assert.deepEqual(ui.getValues().automaticGroups, [], item.label)
      assert.equal(ui.getPicker('automaticGroups'), undefined, item.label)
      assert.equal(ui.hasUseAllAvailableGroupsButton(), false, item.label)
      assert.deepEqual(
        ui.getPicker('excludedGroups')?.options.map((o) => o.value),
        allGroups,
        item.label
      )

      await ui.loadProviderOptions()
      assert.equal(
        requestedUrls.at(-1),
        '/api/token/routing/providers?scope=auto',
        item.label
      )
      const releasedPayload = ui.serializeRouting()
      assert.ok(releasedPayload)
      assert.equal('groups' in releasedPayload, false, item.label)

      // Subsequent mode switches (auto -> specific -> auto, auto -> legacy -> auto)
      // must never silently restore the original allowlist or promote specific draft groups.
      ui.selectChoice('specific')
      assert.equal(ui.getValues().routingGroups.length > 0, true)
      ui.setPickerGroups('routingGroups', item.savedGroups)
      ui.selectChoice('price')
      assert.deepEqual(ui.getValues().automaticGroups, [], item.label)
      assert.equal(ui.hasUseAllAvailableGroupsButton(), false, item.label)

      ui.selectChoice('legacy')
      ui.selectChoice('throughput')
      assert.deepEqual(ui.getValues().automaticGroups, [], item.label)
      assert.equal(ui.hasUseAllAvailableGroupsButton(), false, item.label)
      assert.deepEqual(
        ui.getPicker('excludedGroups')?.options.map((o) => o.value),
        allGroups,
        item.label
      )

      await ui.loadProviderOptions()
      assert.equal(
        requestedUrls.at(-1),
        '/api/token/routing/providers?scope=auto',
        item.label
      )
      const afterSwitchPayload = ui.serializeRouting()
      assert.ok(afterSwitchPayload)
      assert.equal('groups' in afterSwitchPayload, false, item.label)
      assert.equal(afterSwitchPayload.strategy, 'throughput')
    }
  })
})
