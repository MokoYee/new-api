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
import { describe, test } from 'bun:test'
import assert from 'node:assert/strict'

import { QueryClient } from '@tanstack/react-query'

import { CHANNEL_STATUS } from '../../constants'
import type { Channel, GetChannelsResponse } from '../../types'
import { channelsQueryKeys, updateChannelStatusCache } from '../channel-actions'

function channel(id: number, status: number): Channel {
  return { id, status } as Channel
}

function channelList(...items: Channel[]): GetChannelsResponse {
  return {
    success: true,
    data: {
      items,
      total: items.length,
      page: 1,
      page_size: 10,
    },
  }
}

describe('channel status cache', () => {
  test('updates the matching channel in every cached list immediately', () => {
    const queryClient = new QueryClient()
    const regularListKey = channelsQueryKeys.list({ p: 1, page_size: 10 })
    const searchListKey = channelsQueryKeys.list({
      keyword: 'video',
      p: 1,
      page_size: 10,
    })

    queryClient.setQueryData(
      regularListKey,
      channelList(
        channel(101, CHANNEL_STATUS.MANUAL_DISABLED),
        channel(202, CHANNEL_STATUS.ENABLED)
      )
    )
    queryClient.setQueryData(
      searchListKey,
      channelList(channel(101, CHANNEL_STATUS.MANUAL_DISABLED))
    )

    updateChannelStatusCache(queryClient, 101, CHANNEL_STATUS.ENABLED)

    const regularList =
      queryClient.getQueryData<GetChannelsResponse>(regularListKey)
    const searchList =
      queryClient.getQueryData<GetChannelsResponse>(searchListKey)

    assert.equal(regularList?.data?.items[0]?.status, CHANNEL_STATUS.ENABLED)
    assert.equal(regularList?.data?.items[1]?.status, CHANNEL_STATUS.ENABLED)
    assert.equal(searchList?.data?.items[0]?.status, CHANNEL_STATUS.ENABLED)
  })

  test('preserves cached list references when the channel is absent', () => {
    const queryClient = new QueryClient()
    const listKey = channelsQueryKeys.list({ p: 2, page_size: 10 })
    const initialList = channelList(channel(202, CHANNEL_STATUS.ENABLED))
    queryClient.setQueryData(listKey, initialList)

    updateChannelStatusCache(queryClient, 101, CHANNEL_STATUS.ENABLED)

    assert.equal(queryClient.getQueryData(listKey), initialList)
  })
})
