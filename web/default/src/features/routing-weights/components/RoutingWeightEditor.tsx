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
import { useMutation } from '@tanstack/react-query'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { RoutingWeightsError, updateRoutingWeights } from '../api'
import { routingUpdateSchema, type RoutingUpdateForm } from '../lib/forms'
import type { RoutingRow } from '../types'

type RoutingWeightEditorProps = {
  row: RoutingRow
  onClose: () => void
  onRefresh: () => void
}

export function RoutingWeightEditor(props: RoutingWeightEditorProps) {
  const { t } = useTranslation()
  const row = props.row
  const form = useForm<RoutingUpdateForm>({
    resolver: zodResolver(routingUpdateSchema),
    defaultValues: { weight: row.manual_weight, priority: row.manual_priority },
  })
  const saving = useMutation({
    mutationFn: updateRoutingWeights,
    retry: false,
  })
  const conflict =
    saving.error instanceof RoutingWeightsError && saving.error.status === 409

  function save(values: RoutingUpdateForm) {
    const weight = BigInt(values.weight).toString()
    const priority = BigInt(values.priority).toString()
    if (
      (weight === row.manual_weight && priority === row.manual_priority) ||
      saving.isPending ||
      conflict
    ) {
      return
    }
    saving.mutate(
      {
        id: row.id,
        weight,
        priority,
        expected_weight: row.manual_weight,
        expected_priority: row.manual_priority,
      },
      {
        onSuccess: () => {
          toast.success(t('Routing settings saved.'))
          props.onRefresh()
        },
      }
    )
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !saving.isPending) props.onClose()
      }}
    >
      <DialogContent showCloseButton={!saving.isPending}>
        <DialogHeader>
          <DialogTitle>{t('Adjust routing settings')}</DialogTitle>
          <DialogDescription>
            {row.name ? `${row.name} · #${row.id}` : `#${row.id}`}
          </DialogDescription>
        </DialogHeader>
        <form className='space-y-4' onSubmit={form.handleSubmit(save)}>
          <p className='bg-muted/60 rounded-lg p-3 text-sm'>
            {t(
              'This change applies to the entire channel, including all of its groups and models.'
            )}
          </p>
          <div className='grid grid-cols-2 gap-3'>
            <div className='space-y-1.5'>
              <Label htmlFor='routing-manual-weight'>
                {t('Manual weight')}
              </Label>
              <Input
                id='routing-manual-weight'
                inputMode='numeric'
                maxLength={20}
                disabled={saving.isPending}
                aria-invalid={Boolean(form.formState.errors.weight)}
                {...form.register('weight')}
              />
              {form.formState.errors.weight?.message && (
                <p role='alert' className='text-destructive text-xs'>
                  {t(form.formState.errors.weight.message)}
                </p>
              )}
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='routing-manual-priority'>{t('Priority')}</Label>
              <Input
                id='routing-manual-priority'
                maxLength={20}
                disabled={saving.isPending}
                aria-invalid={Boolean(form.formState.errors.priority)}
                {...form.register('priority')}
              />
              {form.formState.errors.priority?.message && (
                <p role='alert' className='text-destructive text-xs'>
                  {t(form.formState.errors.priority.message)}
                </p>
              )}
            </div>
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'With automatic routing on, manual priority and weight apply within similar smoothness. A weight of zero is neutral.'
            )}
          </p>
          {saving.isError && (
            <p role='alert' className='text-destructive text-sm'>
              {conflict
                ? t(
                    'The channel changed since this snapshot. Refresh before editing again.'
                  )
                : saving.error.message ||
                  t('Could not save the routing settings.')}
            </p>
          )}
          <DialogFooter>
            <Button
              type='button'
              variant='outline'
              onClick={props.onClose}
              disabled={saving.isPending}
            >
              {t('Cancel')}
            </Button>
            {conflict ? (
              <Button type='button' onClick={props.onRefresh}>
                {t('Refresh snapshot')}
              </Button>
            ) : (
              <Button
                type='submit'
                disabled={saving.isPending || !form.formState.isDirty}
              >
                {saving.isPending ? t('Saving...') : t('Save channel settings')}
              </Button>
            )}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
