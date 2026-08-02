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
import { formatBillingCurrencyFromUSD } from '@/lib/currency'

import type { KeyLookupLog } from './types'

const priceFormatOptions = {
  digitsLarge: 4,
  digitsSmall: 6,
  abbreviate: false,
}

function formatPrice(price: number): string {
  return formatBillingCurrencyFromUSD(price, priceFormatOptions)
}

export function PricingCell({ log }: { log: KeyLookupLog }) {
  const pricing = log.pricing
  if (!pricing) {
    return <span className='text-muted-foreground/40 text-xs'>—</span>
  }

  const modelPrice = pricing.model_price
  if (modelPrice != null && modelPrice > 0) {
    return (
      <span className='text-xs tabular-nums'>{formatPrice(modelPrice)}</span>
    )
  }

  if (pricing.input_price != null || pricing.output_price != null) {
    const prices: string[] = []
    if (pricing.input_price != null) {
      prices.push(formatPrice(pricing.input_price))
    }
    if (pricing.output_price != null) {
      prices.push(formatPrice(pricing.output_price))
    }
    return <span className='text-xs tabular-nums'>{prices.join(' / ')}/M</span>
  }

  if (pricing.model_ratio == null || pricing.model_ratio <= 0) {
    return <span className='text-muted-foreground/40 text-xs'>—</span>
  }

  const inputPrice = pricing.model_ratio * 2
  const prices = [formatPrice(inputPrice)]
  if (pricing.completion_ratio != null) {
    prices.push(formatPrice(inputPrice * pricing.completion_ratio))
  }

  return <span className='text-xs tabular-nums'>{prices.join(' / ')}/M</span>
}
