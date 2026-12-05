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
import { useId, useMemo } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { MultiSelect, type Option } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'

import { getApiKeyRoutingStrategyLabels, type ApiKeyFormValues } from '../lib'
import { apiKeyRoutingStrategySchema } from '../types'
import '../lib/api-key-routing-i18n'

type RouteChoice = 'legacy' | 'specific' | ApiKeyFormValues['routingStrategy']
type ApiKeyRoutingFieldsProps = {
  groupOptions: Option[]
  groupsLoading: boolean
  groupsUnavailable: boolean
  retryGroups: () => void
  providers: readonly string[]
  providersLoading: boolean
  providersUnavailable: boolean
  providersLoaded: boolean
  providerGroupsReady: boolean
  retryProviders: () => void
}

export function ApiKeyRoutingFields(props: ApiKeyRoutingFieldsProps) {
  const { t } = useTranslation()
  const { control, setValue } = useFormContext<ApiKeyFormValues>()
  const [enabled, mode, strategy] = useWatch({
    control,
    name: ['routingEnabled', 'routingMode', 'routingStrategy'],
  })
  const id = useId()
  const labels = getApiKeyRoutingStrategyLabels(t)
  const choices: { value: RouteChoice; label: string }[] = [
    { value: 'legacy', label: t('Use existing group settings') },
    ...apiKeyRoutingStrategySchema.options.map((value) => ({
      value,
      label: labels[value],
    })),
    { value: 'specific', label: t('Specific providers') },
  ]
  let selected: RouteChoice = 'legacy'
  if (enabled) selected = mode === 'specific' ? 'specific' : strategy

  const select = (value: RouteChoice) => {
    const dirty = { shouldDirty: true }
    setValue('routingEnabled', value !== 'legacy', dirty)
    if (value === 'legacy') return
    setValue('routingMode', value === 'specific' ? 'specific' : 'auto', dirty)
    if (value !== 'specific') setValue('routingStrategy', value, dirty)
  }

  const providerOptions = useMemo<Option[]>(
    () =>
      [...new Set(props.providers)].map((value) => ({ value, label: value })),
    [props.providers]
  )

  return (
    <>
      <fieldset
        className='grid min-w-0 gap-2'
        aria-describedby={`${id}-routing-hint`}
      >
        <legend className='mb-2 text-sm font-medium'>
          {t('Provider routing mode')}
        </legend>
        <div className='grid grid-cols-2 gap-2 sm:grid-cols-3'>
          {choices.map(({ value, label }) => (
            <label
              key={value}
              className='border-input hover:bg-muted/60 has-checked:bg-primary/5 has-checked:border-primary flex min-w-0 cursor-pointer items-center gap-2 rounded-md border px-3 py-2 text-sm break-words'
            >
              <input
                className='accent-primary focus-visible:outline-ring size-4 shrink-0'
                type='radio'
                name={`${id}-routing-mode`}
                value={value}
                checked={selected === value}
                onChange={() => select(value)}
              />
              <span className='min-w-0'>{label}</span>
            </label>
          ))}
        </div>
        <p id={`${id}-routing-hint`} className='text-muted-foreground text-sm'>
          {t(
            'Pick a strategy to automatically use your available groups. Exclusions are optional.'
          )}
        </p>
      </fieldset>
      {enabled && (
        <>
          {mode === 'specific' ? (
            <RoutingGroupPicker
              name='routingGroups'
              options={props.groupOptions}
            />
          ) : (
            <AutomaticGroupFields options={props.groupOptions} />
          )}
          {(props.groupsLoading || props.groupsUnavailable) && (
            <RoutingOptionsStatus
              loading={props.groupsLoading}
              loadingText={t('Loading routing groups…')}
              failureText={t('Could not load routing groups.')}
              onRetry={props.retryGroups}
            />
          )}
          {mode === 'specific' && (
            <ApiKeyProviderPicker
              name='routingProviders'
              options={providerOptions}
            />
          )}
          <ApiKeyProviderPicker
            name='ignoredProviders'
            options={providerOptions}
          />
          {mode === 'specific' && !props.providerGroupsReady && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Select at least one routing group to load available providers.'
              )}
            </p>
          )}
          {(props.providersLoading || props.providersUnavailable) && (
            <RoutingOptionsStatus
              loading={props.providersLoading}
              loadingText={t('Loading routing providers…')}
              failureText={t(
                'Could not load routing providers. Your selections are kept unless you remove them.'
              )}
              onRetry={props.retryProviders}
            />
          )}
          {props.providersLoaded && providerOptions.length === 0 && (
            <p className='text-muted-foreground text-xs'>
              {t('No published providers are available to select.')}
            </p>
          )}
        </>
      )}
    </>
  )
}

function RoutingOptionsStatus(props: {
  loading: boolean
  loadingText: string
  failureText: string
  onRetry: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className='flex flex-wrap items-center gap-2'>
      <p role='status' className='text-muted-foreground text-xs'>
        {props.loading ? props.loadingText : props.failureText}
      </p>
      {!props.loading && (
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={props.onRetry}
        >
          {t('Retry')}
        </Button>
      )}
    </div>
  )
}

function AutomaticGroupFields(props: { options: Option[] }) {
  const { t } = useTranslation()
  const { control, setValue } = useFormContext<ApiKeyFormValues>()
  const [strategy, automaticGroups] = useWatch({
    control,
    name: ['routingStrategy', 'automaticGroups'],
  })
  const exclusionOptions = automaticGroups.length
    ? props.options.filter((option) => automaticGroups.includes(option.value))
    : props.options

  return (
    <>
      {automaticGroups.length > 0 && (
        <div className='grid gap-2'>
          <RoutingGroupPicker name='automaticGroups' options={props.options} />
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='w-fit'
            onClick={() =>
              setValue('automaticGroups', [], { shouldDirty: true })
            }
          >
            {t('Use all available groups')}
          </Button>
        </div>
      )}
      <RoutingGroupPicker name='excludedGroups' options={exclusionOptions} />
      {strategy === 'price' && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Price compares the billing multipliers you pay for the same model.'
          )}
        </p>
      )}
    </>
  )
}

function RoutingGroupPicker(props: {
  name: 'routingGroups' | 'automaticGroups' | 'excludedGroups'
  options: Option[]
}) {
  const { t } = useTranslation()
  const { control, getValues, setValue } = useFormContext<ApiKeyFormValues>()
  let label = t('Routing groups')
  let placeholder = t('Select routing groups')
  let hint = t(
    'Select one or more available groups. With multiple groups, requests can fall back across groups by default.'
  )
  if (props.name === 'automaticGroups') {
    label = t('Previously selected groups')
    hint = t(
      'This key keeps its previous group range unless you switch to all available groups.'
    )
  } else if (props.name === 'excludedGroups') {
    label = t('Excluded groups')
    placeholder = t('Select groups to exclude (optional)')
    hint = t('Only select groups you want automatic routing to skip.')
  }
  return (
    <FormField
      control={control}
      name={props.name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{label}</FormLabel>
          <FormControl>
            <MultiSelect
              options={props.options}
              selected={field.value}
              onChange={(groups) => {
                // Clearing an old allowlist to use all groups requires an explicit action.
                if (props.name !== 'automaticGroups') {
                  field.onChange(groups)
                  return
                }
                if (groups.length > 0) {
                  field.onChange(groups)
                  const excluded = getValues('excludedGroups')
                  const nextExcluded = excluded.filter((group) =>
                    groups.includes(group)
                  )
                  if (nextExcluded.length !== excluded.length) {
                    setValue('excludedGroups', nextExcluded, {
                      shouldDirty: true,
                    })
                  }
                }
              }}
              placeholder={placeholder}
            />
          </FormControl>
          <FormDescription>{hint}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

function ApiKeyProviderPicker(props: {
  name: 'routingProviders' | 'ignoredProviders'
  options: Option[]
}) {
  const { t } = useTranslation()
  const { control } = useFormContext<ApiKeyFormValues>()
  const isPriority = props.name === 'routingProviders'

  return (
    <FormField
      control={control}
      name={props.name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>
            {isPriority ? t('Provider priority') : t('Excluded providers')}
          </FormLabel>
          <FormControl>
            <MultiSelect
              options={props.options}
              selected={field.value}
              onChange={field.onChange}
              placeholder={
                isPriority
                  ? t('Select providers in priority order')
                  : t('Select providers to exclude')
              }
            />
          </FormControl>
          <FormDescription>
            {isPriority
              ? t(
                  'Providers are tried in the order shown. Use the buttons to change their priority.'
                )
              : t(
                  'Only providers published by the administrator and available to you can be added.'
                )}
          </FormDescription>
          {field.value.length > 0 && isPriority && (
            <ApiKeyProviderPriority
              providers={field.value}
              onChange={field.onChange}
            />
          )}
          {field.value.length > 0 && !isPriority && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='w-fit'
              onClick={() => field.onChange([])}
            >
              {t('Clear provider exclusions')}
            </Button>
          )}
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

function ApiKeyProviderPriority(props: {
  providers: string[]
  onChange: (providers: string[]) => void
}) {
  const { t } = useTranslation()

  const move = (index: number, direction: -1 | 1) => {
    const next = [...props.providers]
    const target = index + direction
    if (target < 0 || target >= next.length) return
    const [provider] = next.splice(index, 1)
    next.splice(target, 0, provider)
    props.onChange(next)
  }

  return (
    <ol className='divide-border divide-y rounded-md border'>
      {props.providers.map((provider, index) => (
        <li
          key={provider}
          className='flex flex-wrap items-center gap-2 px-2 py-1.5'
        >
          <span className='min-w-0 flex-1 text-sm break-all'>
            {index + 1}. {provider}
          </span>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={index === 0}
            aria-label={t('Move {{provider}} up', { provider })}
            onClick={() => move(index, -1)}
          >
            {t('Move up')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={index === props.providers.length - 1}
            aria-label={t('Move {{provider}} down', { provider })}
            onClick={() => move(index, 1)}
          >
            {t('Move down')}
          </Button>
        </li>
      ))}
    </ol>
  )
}
