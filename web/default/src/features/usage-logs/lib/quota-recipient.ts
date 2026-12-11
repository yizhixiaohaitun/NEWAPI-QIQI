// Audit ownership identifies the operator, not the recipient.
export function quotaRecipient(params?: Record<string, unknown>): string | null {
  const name = typeof params?.target_username === 'string' ? params.target_username.trim() : ''
  const id = String(params?.target_user_id ?? '')
  if (/^[1-9]\d*$/.test(id)) return name ? `${name} (ID: ${id})` : `ID: ${id}`
  return name || null
}
