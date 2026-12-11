// @ts-expect-error Bun supplies its test runner at runtime.
import { expect, test } from 'bun:test'
import { quotaRecipient } from './quota-recipient'

test('recipient comes from the target snapshot, never the operator', () => {
  expect(quotaRecipient({ target_username: 'alice', target_user_id: 42, admin_username: 'qiqi' })).toBe('alice (ID: 42)')
  expect(quotaRecipient({ target_user_id: 42 })).toBe('ID: 42')
  expect(quotaRecipient({ admin_id: 1, admin_username: 'qiqi' })).toBeNull()
  expect(quotaRecipient()).toBeNull()
})
