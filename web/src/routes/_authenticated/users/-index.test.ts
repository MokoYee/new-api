import { describe, expect, it } from 'bun:test'

import { usersSearchSchema } from './index'

describe('usersSearchSchema', () => {
  it('keeps legacy single group links compatible', () => {
    expect(usersSearchSchema.parse({ group: 'vip' }).group).toEqual(['vip'])
  })

  it('preserves repeated group query values', () => {
    expect(
      usersSearchSchema.parse({ group: ['vip', 'default'] }).group
    ).toEqual(['vip', 'default'])
  })

  it('keeps an absent group filter optional', () => {
    expect(usersSearchSchema.parse({}).group).toBeUndefined()
  })
})
