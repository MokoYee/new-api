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
  parseTiersFromExpr,
  splitBillingExprAndRequestRules,
} from '@/features/pricing/lib/billing-expr'
import {
  tryParsePerSecondVideoPricingConfig,
  tryParseSeedreamPricingConfig,
} from '@/features/pricing/lib/tier-expr'

export function getLogDetailsWidthClass(
  isTieredBilling: boolean,
  billingExpr: string
): string {
  if (!isTieredBilling) return 'sm:max-w-lg'

  if (
    tryParseSeedreamPricingConfig(billingExpr) ||
    tryParsePerSecondVideoPricingConfig(billingExpr)
  ) {
    return 'sm:max-w-2xl'
  }

  const { billingExpr: tierExpr } = splitBillingExprAndRequestRules(billingExpr)
  if (parseTiersFromExpr(tierExpr).length > 0) {
    return 'sm:max-w-4xl lg:max-w-5xl'
  }

  return 'sm:max-w-lg'
}
