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

  it('defaults an absent group filter to an empty list', () => {
    expect(usersSearchSchema.parse({}).group).toEqual([])
  })
})
