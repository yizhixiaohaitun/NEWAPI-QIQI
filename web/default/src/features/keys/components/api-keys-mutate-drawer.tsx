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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, KeyRound, Settings2, WalletCards } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm, type SubmitErrorHandler } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { useStatus } from '@/hooks/use-status'
import { getUserModels } from '@/lib/api'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  createApiKey,
  updateApiKey,
  getApiKey,
  getApiKeyGroups,
  getApiKeyRoutingProviders,
} from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  normalizeRoutingProviderGroups,
  getApiKeyFormSchema,
  type ApiKeyFormValues,
  getApiKeyFormDefaultValues,
  transformFormDataToPayload,
  transformFormDataToUpdatePayload,
  transformApiKeyToFormDefaults,
} from '../lib'
import type { ApiKey } from '../types'
import {
  ApiKeyGroupCombobox,
  type ApiKeyGroupOption,
} from './api-key-group-combobox'
import { ApiKeyRoutingFields } from './api-key-routing-fields'
import { useApiKeys } from './api-keys-provider'
import '@/i18n/token-request-compatibility'

const NO_ROUTING_PROVIDERS: readonly string[] = []

type ApiKeyMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: ApiKey
}

export function ApiKeysMutateDrawer({
  open,
  onOpenChange,
  currentRow,
}: ApiKeyMutateDrawerProps) {
  const { t } = useTranslation()
  const isUpdate = !!currentRow
  const { triggerRefresh } = useApiKeys()
  const { status } = useStatus()
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [activeTab, setActiveTab] = useState('general')
  const [loadedEdit, setLoadedEdit] = useState<{ row: ApiKey; snapshot: ApiKey }>()
  const [failedRow, setFailedRow] = useState<ApiKey>()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const formReady = !currentRow || loadedEdit?.row === currentRow
  const defaultUseAutoGroup = status?.default_use_auto_group === true

  // Fetch models
  const { data: modelsData } = useQuery({
    queryKey: ['user-models'],
    queryFn: getUserModels,
    enabled: open,
    staleTime: 0,
  })

  // Fetch the same user-specific groups used by the legacy selector.
  const groupsQuery = useQuery({
    queryKey: ['api-keys', 'user-groups', userId],
    queryFn: ({ signal }) => getApiKeyGroups(signal),
    enabled: open && userId != null,
    staleTime: 0,
  })

  const models = modelsData?.data || []
  const groupsData = groupsQuery.data
  const groups = useMemo<ApiKeyGroupOption[]>(() => {
    if (!groupsData?.success || !groupsData.data) return []
    return Object.entries(groupsData.data).map(([key, info]) => ({
      value: key,
      label: key,
      desc: info.desc || key,
      ratio: info.ratio,
    }))
  }, [groupsData])
  const routingGroupOptions = useMemo(
    () =>
      groups.filter((group) => group.value !== 'auto' && group.value.trim()),
    [groups]
  )
  const groupsUnavailable =
    groupsQuery.isError || !groupsData?.success || !groupsData.data
  const availableRoutingGroups = useMemo(
    () =>
      groupsUnavailable
        ? null
        : routingGroupOptions.map((group) => group.value),
    [groupsUnavailable, routingGroupOptions]
  )
  const schemaRef = useRef(getApiKeyFormSchema(t, availableRoutingGroups))

  const form = useForm<ApiKeyFormValues>({
    resolver: (values, context, options) =>
      zodResolver(schemaRef.current)(values, context, options),
    defaultValues: getApiKeyFormDefaultValues(false),
  })

  const [
    routingEnabled,
    routingMode,
    routingGroups,
    automaticGroups,
    excludedGroups,
  ] = form.watch([
    'routingEnabled',
    'routingMode',
    'routingGroups',
    'automaticGroups',
    'excludedGroups',
  ])
  const selectedProviderGroups = useMemo(
    () =>
      normalizeRoutingProviderGroups(
        routingGroups ?? [],
        availableRoutingGroups
      ),
    [routingGroups, availableRoutingGroups]
  )
  const isAutomatic = routingMode === 'auto'
  const providerGroupsReady = isAutomatic || selectedProviderGroups.length > 0
  const routingProvidersQuery = useQuery({
    queryKey: [
      'api-keys',
      'routing-providers',
      userId,
      isAutomatic
        ? ['auto', automaticGroups, excludedGroups]
        : ['specific', selectedProviderGroups],
    ],
    queryFn: ({ signal }) =>
      getApiKeyRoutingProviders(
        isAutomatic
          ? { scope: 'auto', groups: automaticGroups, excludedGroups }
          : selectedProviderGroups,
        signal
      ),
    enabled: open && userId != null && routingEnabled && providerGroupsReady,
    retry: false,
    staleTime: 0,
  })
  const availableRoutingProviders =
    routingProvidersQuery.isFetching || routingProvidersQuery.isError
      ? null
      : (routingProvidersQuery.data ?? null)
  schemaRef.current = getApiKeyFormSchema(
    t,
    availableRoutingGroups,
    availableRoutingProviders
  )

  // Do not save an edit until its details have loaded; defaults could clear routing.
  useEffect(() => {
    if (!open) return
    setActiveTab('general')
    if (!currentRow) {
      form.reset(getApiKeyFormDefaultValues(false))
      return
    }

    let active = true
    async function loadToken(row: ApiKey) {
      try {
        const result = await getApiKey(row.id)
        if (!active) return
        if (!result.success || !result.data) {
          setFailedRow(row)
          return
        }
        form.reset(transformApiKeyToFormDefaults(result.data))
        setLoadedEdit({ row, snapshot: result.data })
      } catch {
        if (active) setFailedRow(row)
      }
    }
    void loadToken(currentRow)
    return () => {
      active = false
      setLoadedEdit(undefined)
      setFailedRow(undefined)
    }
  }, [open, currentRow, form])

  // Group-list refreshes may update the legacy fallback, never the routing draft.
  useEffect(() => {
    if (!open || !formReady || groups.length === 0) return
    const group = form.getValues('group')
    if (
      !currentRow &&
      defaultUseAutoGroup &&
      !form.getFieldState('group').isDirty &&
      groups.some((option) => option.value === 'auto')
    ) {
      if (group !== 'auto') {
        form.setValue('group', 'auto')
        form.setValue('cross_group_retry', true)
      }
    } else if (group && !groups.some((option) => option.value === group)) {
      const fallback =
        groups.find((option) => option.value === 'default') ?? groups[0]
      form.setValue('group', fallback.value)
      if (group === 'auto') form.setValue('cross_group_retry', false)
    }
  }, [open, formReady, groups, currentRow, defaultUseAutoGroup, form])

  const onSubmit = async (data: ApiKeyFormValues) => {
    const snapshot = loadedEdit?.row === currentRow ? loadedEdit?.snapshot : undefined
    if (isUpdate && !snapshot) return
    setIsSubmitting(true)
    try {
      if (snapshot) {
        const result = await updateApiKey(
          transformFormDataToUpdatePayload(data, snapshot)
        )
        if (result.success) {
          toast.success(t(SUCCESS_MESSAGES.API_KEY_UPDATED))
          onOpenChange(false)
          triggerRefresh()
        } else {
          toast.error(result.message || t(ERROR_MESSAGES.UPDATE_FAILED))
        }
      } else {
        // Create mode - handle batch creation
        const basePayload = transformFormDataToPayload(data)
        const count = data.tokenCount || 1
        let successCount = 0

        for (let i = 0; i < count; i++) {
          const result = await createApiKey({
            ...basePayload,
            name:
              i === 0 && data.name
                ? data.name
                : `${data.name || 'default'}-${Math.random().toString(36).slice(2, 8)}`,
          })
          if (result.success) {
            successCount++
          } else {
            toast.error(result.message || t(ERROR_MESSAGES.CREATE_FAILED))
            break
          }
        }

        if (successCount > 0) {
          toast.success(
            t('Successfully created {{count}} API Key(s)', {
              count: successCount,
            })
          )
          onOpenChange(false)
          triggerRefresh()
        }
      }
    } catch {
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSubmitting(false)
    }
  }

  const onInvalid: SubmitErrorHandler<ApiKeyFormValues> = (errors) => {
    setActiveTab(
      errors.routingGroups ||
        errors.automaticGroups ||
        errors.excludedGroups ||
        errors.routingProviders ||
        errors.routingStrategy
        ? 'routing'
        : 'general'
    )
    toast.error(t('Please fix the highlighted fields before saving'))
  }

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    if (months === 0 && days === 0 && hours === 0) {
      form.setValue('expired_time', undefined)
      return
    }

    const now = new Date()
    now.setMonth(now.getMonth() + months)
    now.setDate(now.getDate() + days)
    now.setHours(now.getHours() + hours)

    form.setValue('expired_time', now)
  }

  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = getCurrencyLabel()
  const tokensOnly = currencyMeta.kind === 'tokens'
  const quotaLabel = t('Quota ({{currency}})', { currency: currencyLabel })
  const quotaPlaceholder = tokensOnly
    ? t('Enter quota in tokens')
    : t('Enter quota in {{currency}}', { currency: currencyLabel })
  const selectedGroup = form.watch('group')
  const unlimitedQuota = form.watch('unlimited_quota')

  return (
    <Sheet
      open={open}
      onOpenChange={(v) => {
        onOpenChange(v)
        if (!v) {
          form.reset()
        }
      }}
    >
      <SheetContent
        className={sideDrawerContentClassName(
          'max-w-dvw max-sm:right-auto max-sm:left-0 sm:!max-w-[620px]'
        )}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {isUpdate ? t('Update API Key') : t('Create API Key')}
          </SheetTitle>
          <SheetDescription>
            {isUpdate
              ? t('Update the API key by providing necessary info.')
              : t('Add a new API key by providing necessary info.')}
          </SheetDescription>
        </SheetHeader>
        {!formReady && (
          <p role='status' className='text-muted-foreground px-6 py-4 text-sm'>
            {failedRow === currentRow
              ? t(
                  'Could not load this API key. Close and reopen the editor to try again.'
                )
              : t('Loading API key…')}
          </p>
        )}
        {formReady && (
          <Form {...form}>
            <form
              id='api-key-form'
              onSubmit={form.handleSubmit(onSubmit, onInvalid)}
              className={sideDrawerFormClassName('gap-5')}
            >
              <Tabs
                value={activeTab}
                onValueChange={(value) => {
                  if (value === 'general' || value === 'routing') {
                    setActiveTab(value)
                  }
                }}
              >
                <TabsList>
                  <TabsTrigger value='general'>{t('General')}</TabsTrigger>
                  <TabsTrigger value='routing'>
                    {t('Provider routing')}
                  </TabsTrigger>
                </TabsList>
                <TabsContent value='general' className='flex flex-col gap-5'>
                  <SideDrawerSection>
                    <SideDrawerSectionHeader
                      title={t('Basic Information')}
                      description={t('Set API key basic information')}
                      icon={<KeyRound className='size-4' />}
                      iconTone='info'
                    />
                    <FormField
                      control={form.control}
                      name='name'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Name')}</FormLabel>
                          <FormControl>
                            <Input {...field} placeholder={t('Enter a name')} />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    {!routingEnabled && (
                      <>
                        <FormField
                          control={form.control}
                          name='group'
                          render={({ field }) => (
                            <FormItem>
                              <FormLabel>{t('Group')}</FormLabel>
                              <FormControl>
                                <ApiKeyGroupCombobox
                                  options={groups}
                                  value={field.value}
                                  onValueChange={(value) =>
                                    form.setValue('group', value, {
                                      shouldDirty: true,
                                    })
                                  }
                                  placeholder={t('Select a group')}
                                />
                              </FormControl>
                              <FormMessage />
                            </FormItem>
                          )}
                        />

                        {selectedGroup === 'auto' && (
                          <FormField
                            control={form.control}
                            name='cross_group_retry'
                            render={({ field }) => (
                              <FormItem
                                className={sideDrawerSwitchItemClassName()}
                              >
                                <div className='flex flex-col gap-0.5'>
                                  <FormLabel className='text-sm'>
                                    {t('Cross-group retry')}
                                  </FormLabel>
                                  <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                                    {t(
                                      'When enabled, if channels in the current group fail, it will try channels in the next group in order.'
                                    )}
                                  </FormDescription>
                                </div>
                                <FormControl>
                                  <Switch
                                    checked={!!field.value}
                                    onCheckedChange={field.onChange}
                                  />
                                </FormControl>
                              </FormItem>
                            )}
                          />
                        )}
                      </>
                    )}

                    <FormField
                      control={form.control}
                      name='request_compatibility_enabled'
                      render={({ field }) => (
                        <FormItem className={sideDrawerSwitchItemClassName()}>
                          <div className='min-w-0 flex-1 space-y-1'>
                            <FormLabel className='text-sm'>
                              {t('Request compatibility')}
                            </FormLabel>
                            <FormDescription className='text-xs break-words'>
                              <span
                                className='block'
                                title={t(
                                  'Adapts Claude thinking only for proven model capabilities.'
                                )}
                              >
                                • {t('Thinking format adaptation')}
                              </span>
                              <span className='block'>
                                {t(
                                  'Fable 5.2 uses adaptive thinking for disabled thinking or enabled thinking without a budget.'
                                )}
                              </span>
                              <span
                                className='block'
                                title={t(
                                  'Removes temperature/top_p/top_k for Opus 4.7.'
                                )}
                              >
                                • {t('Opus 4.7 sampling parameter adaptation')}
                              </span>
                              <span className='block'>
                                {t(
                                  'Omits non-default temperature for gpt-6-luna; keeps 1.'
                                )}
                              </span>
                              <span className='block'>
                                {t(
                                  'Only on the exact historical thinking signature error before output, removes thinking blocks from completed turns and retries once on the same channel; thinking stays enabled and success is not guaranteed.'
                                )}
                              </span>
                              <span className='block'>
                                {t(
                                  'For paired client-only tool continuations, on HTTP 400 or 429 with the exact invalid thinking signature error, before output and cancellation, compatibility may remove all assistant thinking and redacted thinking blocks and retry once on the same channel. This is lossy best effort; text, tools and settings stay intact, and upstream acceptance is not guaranteed. Ordinary rate limits do not trigger this recovery.'
                                )}
                              </span>
                              <span className='mt-1 block'>
                                {t(
                                  'Enabled for new tokens; you can turn it off.'
                                )}
                              </span>
                              <span className='mt-1 block'>
                                {t(
                                  'Raw passthrough keeps the original request unchanged.'
                                )}
                              </span>
                            </FormDescription>
                          </div>
                          <FormControl>
                            <Switch
                              className='shrink-0'
                              title={t(
                                'Turning this off stops the adjustments above; normal protocol conversion remains.'
                              )}
                              checked={field.value}
                              onCheckedChange={field.onChange}
                            />
                          </FormControl>
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='expired_time'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Expiration Time')}</FormLabel>
                          <div className='grid gap-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center'>
                            <FormControl>
                              <DateTimePicker
                                value={field.value}
                                onChange={field.onChange}
                                placeholder={t('Never expires')}
                                className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                              />
                            </FormControl>
                            <div className='grid grid-cols-4 gap-2 sm:flex'>
                              <Button
                                type='button'
                                variant='outline'
                                size='sm'
                                className='px-2 text-xs sm:px-3 sm:text-sm'
                                onClick={() => handleSetExpiry(0, 0, 0)}
                              >
                                {t('Never')}
                              </Button>
                              <Button
                                type='button'
                                variant='outline'
                                size='sm'
                                className='px-2 text-xs sm:px-3 sm:text-sm'
                                onClick={() => handleSetExpiry(1, 0, 0)}
                              >
                                {t('1 Month')}
                              </Button>
                              <Button
                                type='button'
                                variant='outline'
                                size='sm'
                                className='px-2 text-xs sm:px-3 sm:text-sm'
                                onClick={() => handleSetExpiry(0, 1, 0)}
                              >
                                {t('1 Day')}
                              </Button>
                              <Button
                                type='button'
                                variant='outline'
                                size='sm'
                                className='px-2 text-xs sm:px-3 sm:text-sm'
                                onClick={() => handleSetExpiry(0, 0, 1)}
                              >
                                {t('1 Hour')}
                              </Button>
                            </div>
                          </div>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    {!isUpdate && (
                      <FormField
                        control={form.control}
                        name='tokenCount'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Quantity')}</FormLabel>
                            <FormControl>
                              <Input
                                {...field}
                                type='number'
                                min='1'
                                placeholder={t('Number of keys to create')}
                                onChange={(e) =>
                                  field.onChange(
                                    Number.parseInt(e.target.value, 10) || 1
                                  )
                                }
                              />
                            </FormControl>
                            <FormDescription>
                              {t(
                                'Create multiple API keys at once (random suffix will be added to names)'
                              )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    )}
                  </SideDrawerSection>

                  <SideDrawerSection>
                    <SideDrawerSectionHeader
                      title={t('Quota Settings')}
                      description={t('Set quota amount and limits')}
                      icon={<WalletCards className='size-4' />}
                      iconTone='success'
                    />
                    {!unlimitedQuota && (
                      <FormField
                        control={form.control}
                        name='remain_quota_dollars'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{quotaLabel}</FormLabel>
                            <FormControl>
                              <Input
                                {...field}
                                type='number'
                                min={0}
                                step={tokensOnly ? 1 : 'any'}
                                placeholder={quotaPlaceholder}
                                onChange={(e) =>
                                  field.onChange(
                                    Number.parseFloat(e.target.value) || 0
                                  )
                                }
                              />
                            </FormControl>
                            <FormDescription>
                              {tokensOnly
                                ? t('Enter the quota amount in tokens')
                                : t('Enter the quota amount in {{currency}}', {
                                    currency: currencyLabel,
                                  })}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    )}

                    <FormField
                      control={form.control}
                      name='unlimited_quota'
                      render={({ field }) => (
                        <FormItem className={sideDrawerSwitchItemClassName()}>
                          <div className='flex flex-col gap-0.5'>
                            <FormLabel className='text-sm'>
                              {t('Unlimited Quota')}
                            </FormLabel>
                            <FormDescription className='text-xs'>
                              {t('Enable unlimited quota for this API key')}
                            </FormDescription>
                          </div>
                          <FormControl>
                            <Switch
                              checked={field.value}
                              onCheckedChange={field.onChange}
                            />
                          </FormControl>
                        </FormItem>
                      )}
                    />
                  </SideDrawerSection>

                  <Collapsible
                    open={advancedOpen}
                    onOpenChange={setAdvancedOpen}
                  >
                    <SideDrawerSection>
                      <CollapsibleTrigger
                        render={
                          <button
                            type='button'
                            className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
                          />
                        }
                      >
                        <SideDrawerSectionHeader
                          className='flex-1'
                          title={t('Advanced Settings')}
                          description={t('Set API key access restrictions')}
                          icon={<Settings2 className='size-4' />}
                        />
                        <ChevronDown
                          className={cn(
                            'text-muted-foreground size-4 shrink-0 transition-transform',
                            advancedOpen && 'rotate-180'
                          )}
                        />
                      </CollapsibleTrigger>
                      <CollapsibleContent>
                        <div className='flex flex-col gap-4 pt-2'>
                          <FormField
                            control={form.control}
                            name='model_limits'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>{t('Model Limits')}</FormLabel>
                                <FormControl>
                                  <MultiSelect
                                    options={models.map((m) => ({
                                      label: m,
                                      value: m,
                                    }))}
                                    selected={field.value}
                                    onChange={field.onChange}
                                    placeholder={t(
                                      'Select models (empty for allow all)'
                                    )}
                                  />
                                </FormControl>
                                <FormDescription>
                                  {t(
                                    'Limit which models can be used with this key'
                                  )}
                                </FormDescription>
                                <FormMessage />
                              </FormItem>
                            )}
                          />

                          <FormField
                            control={form.control}
                            name='upstream_timeout'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>
                                  {t('流式/长任务总时长截断')}
                                </FormLabel>
                                <FormControl>
                                  <Input
                                    {...field}
                                    type='number'
                                    min='0'
                                    step='1'
                                    onChange={(event) =>
                                      field.onChange(
                                        Number.parseInt(
                                          event.target.value,
                                          10
                                        ) || 0
                                      )
                                    }
                                  />
                                </FormControl>
                                <FormDescription>
                                  {t(
                                    '适用于流式、Realtime 和异步任务提交，单位：秒。填写 0 表示不限制总时长；该设置不同于全局流式空闲超时。'
                                  )}
                                </FormDescription>
                                <FormMessage />
                              </FormItem>
                            )}
                          />

                          <FormField
                            control={form.control}
                            name='first_byte_timeout'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>{t('流式首字超时断开')}</FormLabel>
                                <FormControl>
                                  <Input
                                    value={field.value ?? ''}
                                    type='number'
                                    min='0'
                                    step='1'
                                    placeholder={t('跟随全局设置')}
                                    onChange={(event) => {
                                      const value = event.target.value
                                      field.onChange(value === '' ? null : Number.parseInt(value, 10) || 0)
                                    }}
                                  />
                                </FormControl>
                                <FormDescription>
                                  {t('仅适用于流式请求，单位：秒。留空跟随全局设置，填写 0 表示关闭；首字前超时会直接断开且不切换渠道。')}
                                </FormDescription>
                                <FormMessage />
                              </FormItem>
                            )}
                          />

                          <FormField
                            control={form.control}
                            name='non_stream_upstream_timeout'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>{t('非流式请求超时截断')}</FormLabel>
                                <FormControl>
                                  <Input
                                    {...field}
                                    type='number'
                                    min='0'
                                    step='1'
                                    onChange={(event) =>
                                      field.onChange(
                                        Number.parseInt(
                                          event.target.value,
                                          10
                                        ) || 0
                                      )
                                    }
                                  />
                                </FormControl>
                                <FormDescription>
                                  {t(
                                    '仅适用于普通同步非流式请求，单位：秒。填写 0 表示不限制；不影响 Realtime、异步任务或流式请求。'
                                  )}
                                </FormDescription>
                                <FormMessage />
                              </FormItem>
                            )}
                          />

                          <FormField
                            control={form.control}
                            name='allow_ips'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>
                                  {t('IP Whitelist (supports CIDR)')}
                                </FormLabel>
                                <FormControl>
                                  <Textarea
                                    {...field}
                                    className='min-h-20 resize-none'
                                    placeholder={t(
                                      'One IP per line (empty for no restriction)'
                                    )}
                                    rows={3}
                                  />
                                </FormControl>
                                <FormDescription>
                                  {t(
                                    'Do not over-trust this feature. IP may be spoofed. Please use with nginx, CDN and other gateways.'
                                  )}
                                </FormDescription>
                                <FormMessage />
                              </FormItem>
                            )}
                          />
                        </div>
                      </CollapsibleContent>
                    </SideDrawerSection>
                  </Collapsible>
                </TabsContent>
                <TabsContent value='routing'>
                  <SideDrawerSection>
                    <ApiKeyRoutingFields
                      groupOptions={
                        groupsUnavailable ? [] : routingGroupOptions
                      }
                      groupsLoading={
                        groupsQuery.isFetching && groupsUnavailable
                      }
                      groupsUnavailable={groupsUnavailable}
                      retryGroups={() => void groupsQuery.refetch()}
                      providers={
                        availableRoutingProviders ?? NO_ROUTING_PROVIDERS
                      }
                      providersLoading={routingProvidersQuery.isFetching}
                      providersUnavailable={routingProvidersQuery.isError}
                      providersLoaded={
                        routingProvidersQuery.isSuccess &&
                        !routingProvidersQuery.isFetching
                      }
                      providerGroupsReady={providerGroupsReady}
                      retryProviders={() =>
                        void routingProvidersQuery.refetch()
                      }
                    />
                  </SideDrawerSection>
                </TabsContent>
              </Tabs>
            </form>
          </Form>
        )}
        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose
            render={<Button variant='outline' className='w-full sm:w-auto' />}
          >
            {t('Close')}
          </SheetClose>
          <Button
            type='button'
            onClick={form.handleSubmit(onSubmit, onInvalid)}
            disabled={!formReady || isSubmitting}
            className='w-full sm:w-auto'
          >
            {isSubmitting ? t('Saving...') : t('Save changes')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
