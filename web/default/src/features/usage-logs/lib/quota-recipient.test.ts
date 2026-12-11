// @ts-expect-error Bun supplies its test runner at runtime.
import { expect, test } from 'bun:test'
import { quotaRecipient } from './quota-recipient'

test('recipient comes from the target snapshot, never the operator', () => {
  expect(quotaRecipient({ target_username: 'alice', target_user_id: 42, admin_username: 'qiqi' })).toBe('alice (ID: 42)')
  expect(quotaRecipient({ target_user_id: 42 })).toBe('ID: 42')
  expect(quotaRecipient({ admin_id: 1, admin_username: 'qiqi' })).toBeNull()
  expect(quotaRecipient()).toBeNull()
})

test('increase and decrease rows show the target separately from the operator', async () => {
  const { renderAuditContent } = await import('./format')
  const t = (key: string, opts?: Record<string, unknown>) =>
    key.replace(/\{\{(\w+)\}\}/g, (_, name: string) => String(opts?.[name] ?? ''))
  for (const action of ['user.quota_add', 'user.quota_subtract']) {
    expect(renderAuditContent({ op: { action, params: { quota: 10, target_username: 'alice', target_user_id: 42, admin_username: 'qiqi' } } }, t)).toContain('Target User: alice (ID: 42)')
    expect(renderAuditContent({ op: { action, params: { quota: 10 } } }, t)).not.toContain('qiqi')
  }
})
