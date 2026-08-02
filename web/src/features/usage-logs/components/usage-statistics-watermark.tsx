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
import { useEffect, useMemo, useState, type ReactNode } from 'react'

import dayjs from '@/lib/dayjs'
import { useAuthStore } from '@/stores/auth-store'

interface UsageStatisticsWatermarkProps {
  children: ReactNode
}

const watermarkTimeFormat = 'YYYY-MM-DD HH:mm'

function escapeSvgText(value: string) {
  return value.replaceAll(/[&<>'"]/g, (character) => {
    switch (character) {
      case '&':
        return '&amp;'
      case '<':
        return '&lt;'
      case '>':
        return '&gt;'
      case "'":
        return '&apos;'
      case '"':
        return '&quot;'
      default:
        return character
    }
  })
}

export function UsageStatisticsWatermark(props: UsageStatisticsWatermarkProps) {
  const username = useAuthStore((state) => state.auth.user?.username || '-')
  const [displayTime, setDisplayTime] = useState(() =>
    dayjs().format(watermarkTimeFormat)
  )

  useEffect(() => {
    const intervalId = window.setInterval(() => {
      setDisplayTime(dayjs().format(watermarkTimeFormat))
    }, 60_000)

    return () => window.clearInterval(intervalId)
  }, [])

  const backgroundImage = useMemo(() => {
    const safeUsername = escapeSvgText(username)
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="280" height="140" viewBox="0 0 280 140"><g transform="translate(140 70) rotate(-25)" fill="#64748b" text-anchor="middle" font-family="Arial, sans-serif"><text y="-9" font-size="14" font-weight="600">${safeUsername}</text><text y="13" font-size="13">${displayTime}</text></g></svg>`
    return `url("data:image/svg+xml,${encodeURIComponent(svg)}")`
  }, [displayTime, username])

  return (
    <div className='relative h-full min-h-0'>
      <div
        aria-hidden='true'
        className='pointer-events-none absolute inset-0 z-20 opacity-[0.09] select-none dark:opacity-[0.12]'
        style={{
          backgroundImage,
          backgroundRepeat: 'repeat',
          backgroundSize: '280px 140px',
        }}
      />
      <div className='relative z-0 h-full min-h-0'>{props.children}</div>
    </div>
  )
}
