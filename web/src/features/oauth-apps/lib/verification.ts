// 摘要绑定实际传输的 JSON 正文；凭证只供单次管理员写操作使用。
export async function verificationContext(
  data: unknown,
  clientID: string,
  action: 'create' | 'update' | 'rotate'
) {
  const bytes = new TextEncoder().encode(JSON.stringify(data))
  const hash = await crypto.subtle.digest('SHA-256', bytes)
  const payloadHash = Array.from(new Uint8Array(hash), (byte) =>
    byte.toString(16).padStart(2, '0')
  ).join('')
  return { client_id: clientID, action, payload_hash: payloadHash }
}
