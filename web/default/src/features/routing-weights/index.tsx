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
import { useQuery } from '@tanstack/react-query'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { hasPermission } from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'
import '@/i18n/adaptive-routing'

import { getRoutingOptions, getRoutingPool, RoutingWeightsError } from './api'
import { RoutingPoolResults } from './components/RoutingPoolResults'
import { RoutingWeightEditor } from './components/RoutingWeightEditor'
import {
  DEFAULT_ROUTING_EXPERIENCE,
  routingExperienceLabels,
  routingQuerySchema,
  toRoutingPoolQuery,
} from './lib/forms'
import type { RoutingPool, RoutingPoolQuery, RoutingRow } from './types'

const initialFields = {
  group: '',
  model: '',
  path: '/v1/chat/completions',
  experience: DEFAULT_ROUTING_EXPERIENCE,
  retry: '0',
  excluded: '',
}

type Lookup = {
  query: RoutingPoolQuery
} & (
  | { state: 'loading' }
  | { state: 'error'; message: string }
  | { state: 'ready'; pool: RoutingPool }
)

export function RoutingWeights() {
  const { t } = useTranslation()
  const editable = useAuthStore((state) =>
    hasPermission(state.auth.user, 'channel', 'write')
  )
  const [fields, setFields] = useState(initialFields)
  const [validationError, setValidationError] = useState('')
  const [lookup, setLookup] = useState<Lookup | null>(null)
  const [editing, setEditing] = useState<{
    row: RoutingRow
    query: RoutingPoolQuery
  } | null>(null)
  const poolRequest = useRef<AbortController | null>(null)

  const groups = useQuery({
    queryKey: ['routing-weights', 'options'],
    queryFn: ({ signal }) => getRoutingOptions('', signal),
    retry: false,
  })
  const modelOptions = useQuery({
    queryKey: ['routing-weights', 'options', fields.group],
    queryFn: ({ signal }) => getRoutingOptions(fields.group, signal),
    enabled: Boolean(fields.group),
    retry: false,
  })
  const groupNames = (groups.data?.groups ?? []).filter(
    (group) => group !== 'auto'
  )

  const draft = routingQuerySchema.safeParse(fields)
  const stale =
    lookup?.state === 'ready' &&
    (!draft.success ||
      JSON.stringify(toRoutingPoolQuery(draft.data)) !==
        JSON.stringify(lookup.query))

  useEffect(() => () => poolRequest.current?.abort(), [])

  async function loadPool(query: RoutingPoolQuery) {
    poolRequest.current?.abort()
    const request = new AbortController()
    poolRequest.current = request
    setLookup({ state: 'loading', query })
    try {
      const pool = await getRoutingPool(query, request.signal)
      if (!request.signal.aborted) setLookup({ state: 'ready', query, pool })
    } catch (error) {
      if (request.signal.aborted) return
      setLookup({
        state: 'error',
        query,
        message: error instanceof RoutingWeightsError ? error.message : '',
      })
    }
  }

  function setField(key: keyof typeof initialFields, value: string) {
    setFields((current) => ({ ...current, [key]: value }))
    setValidationError('')
  }

  function inspect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (lookup?.state === 'loading') return
    const result = routingQuerySchema.safeParse(fields)
    if (!result.success) {
      setValidationError(result.error.issues[0].message)
      return
    }
    setValidationError('')
    void loadPool(toRoutingPoolQuery(result.data))
  }

  function refreshAfterEdit() {
    if (!editing) return
    setEditing(null)
    void loadPool(editing.query)
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Routing Weights')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <div className='space-y-4'>
          <Alert>
            <AlertDescription>
              <p>
                {t(
                  'For auto, select the actual group used by the request. The lookup only covers the selected group on this node.'
                )}
              </p>
              <p>
                {t(
                  'View the theoretical in-pool chance, not actual traffic. Automatic routing considers smoothness before manual preferences.'
                )}
              </p>
            </AlertDescription>
          </Alert>

          <form className='space-y-4 rounded-lg border p-4' onSubmit={inspect}>
            <div className='grid gap-4 sm:grid-cols-2 lg:grid-cols-4'>
              <div className='min-w-0 space-y-2'>
                <Label htmlFor='routing-group'>{t('Actual group')}</Label>
                <NativeSelect
                  className='w-full'
                  id='routing-group'
                  value={fields.group}
                  onChange={(event) => setField('group', event.target.value)}
                  disabled={groups.isPending}
                >
                  <NativeSelectOption value=''>
                    {groups.isPending
                      ? t('Loading...')
                      : t('Select an actual group')}
                  </NativeSelectOption>
                  {groupNames.map((group) => (
                    <NativeSelectOption key={group} value={group}>
                      {group}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                {groups.isSuccess && groupNames.length === 0 && (
                  <p className='text-muted-foreground text-sm'>
                    {t('No actual groups available.')}
                  </p>
                )}
              </div>
              <div className='min-w-0 space-y-2'>
                <Label htmlFor='routing-model'>
                  {t('Original model name')}
                </Label>
                <Input
                  id='routing-model'
                  value={fields.model}
                  list='routing-model-candidates'
                  autoComplete='off'
                  aria-describedby='routing-model-help'
                  onChange={(event) => setField('model', event.target.value)}
                />
                <datalist id='routing-model-candidates'>
                  {(modelOptions.data?.models ?? []).map((model) => (
                    <option key={model} value={model} />
                  ))}
                </datalist>
                <p
                  id='routing-model-help'
                  className='text-muted-foreground text-sm'
                >
                  {t(
                    'Choose a suggested model or type the exact name or alias sent by the client.'
                  )}
                </p>
              </div>
              <div className='min-w-0 space-y-2'>
                <Label htmlFor='routing-path'>{t('API path')}</Label>
                <Input
                  id='routing-path'
                  value={fields.path}
                  placeholder='/v1/chat/completions'
                  onChange={(event) => setField('path', event.target.value)}
                />
              </div>
              <div className='min-w-0 space-y-2'>
                <Label htmlFor='routing-experience'>{t('Response mode')}</Label>
                <NativeSelect
                  className='w-full'
                  id='routing-experience'
                  name='experience'
                  aria-describedby='routing-experience-help'
                  value={fields.experience}
                  onChange={(event) =>
                    setField('experience', event.target.value)
                  }
                >
                  {Object.entries(routingExperienceLabels).map(
                    ([value, label]) => (
                      <NativeSelectOption key={value} value={value}>
                        {t(label)}
                      </NativeSelectOption>
                    )
                  )}
                </NativeSelect>
              </div>
            </div>
            <p
              id='routing-experience-help'
              className='text-muted-foreground text-sm'
            >
              {t(
                fields.experience === 'nonstream'
                  ? 'Non-streaming measures the wait for the complete response, not streaming stalls.'
                  : 'Streaming measures the wait for the first output and stalls during output.'
              )}
            </p>
            {groups.isError && (
              <LookupError
                message={t('Could not load groups.')}
                detail={groups.error.message}
                retry={() => void groups.refetch()}
              />
            )}
            {fields.group && modelOptions.isError && (
              <LookupError
                message={t(
                  'Could not load model suggestions. You can still type the model name.'
                )}
                detail={modelOptions.error.message}
                retry={() => void modelOptions.refetch()}
              />
            )}
            <details className='space-y-3 text-sm'>
              <summary className='w-fit cursor-pointer font-medium'>
                {t('Retry and exclusions')}
              </summary>
              <div className='grid gap-4 sm:grid-cols-2'>
                <div className='space-y-2'>
                  <Label htmlFor='routing-retry'>
                    {t('Retry index (0 = first selection)')}
                  </Label>
                  <Input
                    id='routing-retry'
                    inputMode='numeric'
                    value={fields.retry}
                    onChange={(event) => setField('retry', event.target.value)}
                  />
                </div>
                <div className='space-y-2'>
                  <Label htmlFor='routing-excluded'>
                    {t('Excluded channel IDs (comma-separated)')}
                  </Label>
                  <Input
                    id='routing-excluded'
                    placeholder='1,2'
                    value={fields.excluded}
                    onChange={(event) =>
                      setField('excluded', event.target.value)
                    }
                  />
                </div>
              </div>
            </details>
            {validationError && <LookupError message={t(validationError)} />}
            <div className='flex flex-wrap gap-2'>
              <Button type='submit' disabled={lookup?.state === 'loading'}>
                {t('Inspect pool')}
              </Button>
              {lookup?.state === 'ready' && (
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => void loadPool(lookup.query)}
                >
                  {t('Refresh inspected pool')}
                </Button>
              )}
            </div>
          </form>

          {lookup?.state === 'loading' && (
            <p role='status' className='text-muted-foreground text-sm'>
              {t('Loading...')}
            </p>
          )}
          {lookup?.state === 'error' && (
            <LookupError
              message={t('Could not load the routing pool.')}
              detail={lookup.message}
              retry={() => void loadPool(lookup.query)}
            />
          )}
          {lookup?.state === 'ready' && (
            <RoutingPoolResults
              pool={lookup.pool}
              scope={lookup.query}
              editable={editable}
              stale={stale}
              onEdit={(row) => setEditing({ row, query: lookup.query })}
            />
          )}
        </div>
        {editing && (
          <RoutingWeightEditor
            row={editing.row}
            onClose={() => setEditing(null)}
            onRefresh={refreshAfterEdit}
          />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function LookupError({
  message,
  detail,
  retry,
}: {
  message: string
  detail?: string
  retry?: () => void
}) {
  const { t } = useTranslation()
  return (
    <Alert variant='destructive'>
      <AlertDescription className='flex flex-wrap items-center gap-2'>
        <span>
          {message}
          {detail ? ` ${detail}` : ''}
        </span>
        {retry && (
          <Button type='button' variant='outline' size='sm' onClick={retry}>
            {t('Retry')}
          </Button>
        )}
      </AlertDescription>
    </Alert>
  )
}
