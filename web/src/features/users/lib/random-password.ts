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
const RANDOM_PASSWORD_LENGTH = 16
const RANDOM_PASSWORD_GROUPS = [
  'ABCDEFGHJKLMNPQRSTUVWXYZ',
  'abcdefghijkmnopqrstuvwxyz',
  '23456789',
  '!@#$%^&*',
] as const
const RANDOM_PASSWORD_CHARS = RANDOM_PASSWORD_GROUPS.join('')

function randomIndex(max: number) {
  if (max <= 0) return 0
  const values = new Uint32Array(1)
  const limit = Math.floor(0x100000000 / max) * max
  do {
    globalThis.crypto.getRandomValues(values)
  } while (values[0] >= limit)
  return values[0] % max
}

function charAtRandom(chars: string) {
  return chars.charAt(randomIndex(chars.length))
}

export function generateRandomPassword() {
  const chars = RANDOM_PASSWORD_GROUPS.map(charAtRandom)
  while (chars.length < RANDOM_PASSWORD_LENGTH) {
    chars.push(charAtRandom(RANDOM_PASSWORD_CHARS))
  }
  for (let index = chars.length - 1; index > 0; index--) {
    const swapIndex = randomIndex(index + 1)
    ;[chars[index], chars[swapIndex]] = [chars[swapIndex], chars[index]]
  }
  return chars.join('')
}
