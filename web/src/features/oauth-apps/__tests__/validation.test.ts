import { describe, expect, it } from 'vitest'

import { clientSchema } from '../lib/schema'

const values = {
  name: 'Test application',
  description: '',
  homepage: 'https://app.example',
  logo_url: '',
  callbacks: 'https://app.example/callback',
  enabled: true,
  allow_personal_token: false,
}
describe('OAuth application callback registration', () => {
  it('accepts multiple exact callbacks and loopback development URLs', () => {
    expect(
      clientSchema.safeParse({
        ...values,
        callbacks: `${values.callbacks}\nhttp://localhost:3000/callback`,
      }).success
    ).toBe(true)
  })
  it.each([
    '',
    'https://*.example/callback',
    'https://app.example/#fragment',
    'http://public.example/callback',
    'https://app.example/?code=stale',
    'https://app.example/callback\nhttps://app.example/callback',
  ])('rejects unsafe or ambiguous callback %s', (callbacks) => {
    expect(clientSchema.safeParse({ ...values, callbacks }).success).toBe(false)
  })
})
