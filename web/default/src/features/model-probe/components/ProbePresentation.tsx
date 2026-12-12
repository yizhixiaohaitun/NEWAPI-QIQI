/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { CircleAlert, RotateCw } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

const toneClasses = {
  positive:
    'border-emerald-600/25 bg-emerald-500/10 text-emerald-800 dark:text-emerald-300',
  warning:
    'border-amber-600/25 bg-amber-500/10 text-amber-900 dark:text-amber-200',
  neutral: 'bg-muted/60 text-muted-foreground',
  strong: 'border-transparent bg-foreground text-background',
  danger: 'border-destructive/30 bg-destructive/10 text-destructive',
} as const

export type ProbeTone = keyof typeof toneClasses

export function ProbeBadge(props: {
  tone?: ProbeTone
  children: ReactNode
  className?: string
}) {
  return (
    <Badge
      variant='outline'
      className={cn(toneClasses[props.tone ?? 'neutral'], props.className)}
    >
      {props.children}
    </Badge>
  )
}

export function PanelNotice(props: {
  children: ReactNode
  tone?: 'warning' | 'danger'
  onRetry?: () => void
}) {
  const { t } = useTranslation()
  return (
    <div
      role={props.tone === 'danger' ? 'alert' : 'status'}
      className={cn(
        'flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2.5 text-sm',
        toneClasses[props.tone ?? 'warning']
      )}
    >
      <div className='flex min-w-0 flex-1 items-start gap-2'>
        <CircleAlert aria-hidden className='mt-0.5 size-4 shrink-0' />
        <span>{props.children}</span>
      </div>
      {props.onRetry && (
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={props.onRetry}
        >
          <RotateCw aria-hidden />
          {t('modelProbe.retry')}
        </Button>
      )}
    </div>
  )
}
