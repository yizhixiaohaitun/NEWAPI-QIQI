import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

const locales = new Map([
  ['zhCN', 'zh-CN'],
  ['zhTW', 'zh-TW'],
])

export function useProbeFormat() {
  const { i18n } = useTranslation()
  const language = i18n.resolvedLanguage || i18n.language || 'en'
  const locale = locales.get(language) ?? language
  return useMemo(() => {
    const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 3 })
    const signed = new Intl.NumberFormat(locale, {
      maximumFractionDigits: 3,
      signDisplay: 'exceptZero',
    })
    const percent = new Intl.NumberFormat(locale, {
      maximumFractionDigits: 3,
      style: 'percent',
      signDisplay: 'exceptZero',
    })
    const date = new Intl.DateTimeFormat(locale, {
      dateStyle: 'short',
      timeStyle: 'medium',
    })
    return {
      number: (value?: number | null) =>
        value == null ? '—' : number.format(value),
      signed: (value: number | null) =>
        value === null ? '—' : signed.format(value),
      percent: (value: number | null) =>
        value === null ? '—' : percent.format(value / 100),
      date: (value: number) => {
        if (value <= 0) return '—'
        const milliseconds = value < 1e12 ? value * 1000 : value
        return Number.isNaN(new Date(milliseconds).getTime())
          ? '—'
          : date.format(milliseconds)
      },
    }
  }, [locale])
}
