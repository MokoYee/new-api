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
import {
  BILLING_PRICING_VARS,
  parseTiersFromExpr,
  splitBillingExprAndRequestRules,
} from '@/features/pricing/lib/billing-expr'
import {
  tryParsePerSecondVideoPricingConfig,
  tryParseSeedreamPricingConfig,
  tryParseVideoPricingConfig,
} from '@/features/pricing/lib/tier-expr'

export function getLogDetailsWidthClass(
  isTieredBilling: boolean,
  billingExpr: string
): string {
  if (!isTieredBilling) return 'sm:max-w-lg'

  if (
    tryParseSeedreamPricingConfig(billingExpr) ||
    tryParseVideoPricingConfig(billingExpr) ||
    tryParsePerSecondVideoPricingConfig(billingExpr)
  ) {
    return 'sm:max-w-2xl'
  }

  // Output-only video tiers still render a resolution matrix even when the
  // expression has no input-video branch.
  if (
    billingExpr.includes('param("resolution")') &&
    billingExpr.includes('tier(')
  ) {
    return 'sm:max-w-2xl'
  }

  const { billingExpr: tierExpr } = splitBillingExprAndRequestRules(billingExpr)
  const tiers = parseTiersFromExpr(tierExpr)
  if (tiers.length > 0) {
    const visiblePriceFieldCount = BILLING_PRICING_VARS.filter((priceVar) => {
      if (!priceVar.field) return false
      return tiers.some(
        (tier) => Number(tier[priceVar.field as keyof typeof tier] || 0) > 0
      )
    }).length
    if (visiblePriceFieldCount <= 1) {
      return 'sm:max-w-2xl'
    }
    return 'sm:max-w-4xl lg:max-w-5xl'
  }

  return 'sm:max-w-lg'
}
