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
export interface FrontendUpdateCandidate {
  readonly signature: string
  readonly confirmations: number
}

interface FrontendUpdateConfirmation {
  candidate: FrontendUpdateCandidate
  confirmed: boolean
}

export function advanceFrontendUpdateCandidate(
  previous: FrontendUpdateCandidate | null,
  signature: string,
  requiredConfirmations: number
): FrontendUpdateConfirmation {
  const confirmations =
    previous?.signature === signature ? previous.confirmations + 1 : 1
  const candidate = { signature, confirmations }

  return {
    candidate,
    confirmed: confirmations >= Math.max(1, requiredConfirmations),
  }
}
