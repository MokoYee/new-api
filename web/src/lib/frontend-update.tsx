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
import { Refresh01Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import i18next from 'i18next'
import { toast } from 'sonner'

import {
  advanceFrontendUpdateCandidate,
  type FrontendUpdateCandidate,
} from './frontend-update-state'

const UPDATE_CHECK_INTERVAL_MS = 5 * 60 * 1000
const UPDATE_CHECK_MIN_GAP_MS = 60 * 1000
const UPDATE_CHECK_TIMEOUT_MS = 10 * 1000
const UPDATE_CONFIRMATION_INTERVAL_MS = 5 * 1000
const UPDATE_CONFIRMATION_REQUIRED = 3
const UPDATE_TOAST_ID = 'frontend-update-available'
const FRONTEND_REFRESH_PARAM = '_frontend_refresh'
const FRONTEND_UPDATE_SESSION_KEY = 'frontend-update-notified-revisions'

let updateChecksStarted = false
let checkInFlight = false
let updateDetected = false
let lastCheckAt = 0
let pendingUpdateCandidate: FrontendUpdateCandidate | null = null
let pendingUpdateCheckTimer: number | undefined

const FRONTEND_ASSET_ERROR_PATTERN =
  /ChunkLoadError|Loading (?:CSS )?chunk .+ failed|Failed to fetch dynamically imported module|Importing a module script failed|error loading dynamically imported module|Unable to preload CSS/i

export function isFrontendAssetLoadError(error: unknown): boolean {
  if (typeof error === 'string') {
    return FRONTEND_ASSET_ERROR_PATTERN.test(error)
  }
  if (!(error instanceof Error)) return false
  return FRONTEND_ASSET_ERROR_PATTERN.test(`${error.name}: ${error.message}`)
}

export function clearFrontendRefreshMarker(): void {
  const currentUrl = new URL(window.location.href)
  if (!currentUrl.searchParams.has(FRONTEND_REFRESH_PARAM)) return

  currentUrl.searchParams.delete(FRONTEND_REFRESH_PARAM)
  window.history.replaceState(window.history.state, '', currentUrl)
}

export function reloadLatestFrontend(): void {
  const refreshUrl = new URL(window.location.href)
  refreshUrl.searchParams.set(FRONTEND_REFRESH_PARAM, String(Date.now()))
  window.location.replace(refreshUrl)
}

function getFrontendAssetUrls(documentRoot: Document): string[] {
  const assetUrls = new Set<string>()
  const candidates = [
    ...documentRoot.querySelectorAll<HTMLScriptElement>('script[src]'),
    ...documentRoot.querySelectorAll<HTMLLinkElement>(
      'link[rel="stylesheet"][href]'
    ),
  ]

  for (const element of candidates) {
    const rawUrl =
      element instanceof HTMLScriptElement ? element.src : element.href
    if (!rawUrl) continue

    try {
      const assetUrl = new URL(rawUrl, window.location.origin)
      if (assetUrl.pathname.startsWith('/static/')) {
        assetUrls.add(
          `${assetUrl.origin}${assetUrl.pathname}${assetUrl.search}`
        )
      }
    } catch {
      // 第三方异常地址不属于当前构建资源，忽略后继续比较其余入口文件。
    }
  }

  return [...assetUrls].sort()
}

function getFrontendAssetSignature(documentRoot: Document): string {
  return getFrontendAssetUrls(documentRoot).join('|')
}

interface FrontendAssetManifest {
  signature: string
  assetUrls: string[]
}

function getFrontendAssetManifest(
  documentRoot: Document
): FrontendAssetManifest {
  const assetUrls = getFrontendAssetUrls(documentRoot)
  return {
    signature: assetUrls.join('|'),
    assetUrls,
  }
}

async function fetchLatestFrontendManifest(): Promise<FrontendAssetManifest | null> {
  const controller = new AbortController()
  const timeoutId = window.setTimeout(
    () => controller.abort(),
    UPDATE_CHECK_TIMEOUT_MS
  )

  try {
    const checkUrl = new URL('/', window.location.origin)
    checkUrl.searchParams.set('_frontend_update_check', String(Date.now()))
    const response = await fetch(checkUrl, {
      cache: 'no-store',
      credentials: 'same-origin',
      headers: { Accept: 'text/html' },
      signal: controller.signal,
    })
    if (!response.ok) return null

    const contentType = response.headers.get('Content-Type') || ''
    if (!contentType.toLowerCase().includes('text/html')) return null

    const html = await response.text()
    const latestDocument = new DOMParser().parseFromString(html, 'text/html')
    const manifest = getFrontendAssetManifest(latestDocument)
    return manifest.signature ? manifest : null
  } catch {
    return null
  } finally {
    window.clearTimeout(timeoutId)
  }
}

async function areFrontendAssetsAvailable(
  assetUrls: string[]
): Promise<boolean> {
  if (assetUrls.length === 0) return false

  const controller = new AbortController()
  const timeoutId = window.setTimeout(
    () => controller.abort(),
    UPDATE_CHECK_TIMEOUT_MS
  )

  try {
    const results = await Promise.all(
      assetUrls.map(async (assetUrl) => {
        try {
          const response = await fetch(assetUrl, {
            method: 'HEAD',
            cache: 'no-store',
            credentials: 'same-origin',
            signal: controller.signal,
          })
          return response.ok
        } catch {
          return false
        }
      })
    )
    return results.every(Boolean)
  } finally {
    window.clearTimeout(timeoutId)
  }
}

function getNotifiedFrontendRevisions(): string[] {
  try {
    const raw = window.sessionStorage.getItem(FRONTEND_UPDATE_SESSION_KEY)
    if (!raw) return []

    const revisions: unknown = JSON.parse(raw)
    if (!Array.isArray(revisions)) return []
    return revisions.filter(
      (revision): revision is string => typeof revision === 'string'
    )
  } catch {
    return []
  }
}

function hasNotifiedFrontendRevision(signature: string): boolean {
  return getNotifiedFrontendRevisions().includes(signature)
}

function markFrontendRevisionNotified(signature: string): void {
  try {
    const revisions = getNotifiedFrontendRevisions().filter(
      (revision) => revision !== signature
    )
    // 只保留最近几个版本，避免长期会话的 sessionStorage 无限制增长。
    revisions.push(signature)
    window.sessionStorage.setItem(
      FRONTEND_UPDATE_SESSION_KEY,
      JSON.stringify(revisions.slice(-8))
    )
  } catch {
    // sessionStorage 被禁用时仍保持当前页面生命周期内的防重复逻辑。
  }
}

function resetPendingFrontendUpdate(): void {
  pendingUpdateCandidate = null
  if (pendingUpdateCheckTimer !== undefined) {
    window.clearTimeout(pendingUpdateCheckTimer)
    pendingUpdateCheckTimer = undefined
  }
}

function scheduleFrontendUpdateConfirmation(currentSignature: string): void {
  if (pendingUpdateCheckTimer !== undefined) return

  pendingUpdateCheckTimer = window.setTimeout(() => {
    pendingUpdateCheckTimer = undefined
    void checkForFrontendUpdate(currentSignature)
  }, UPDATE_CONFIRMATION_INTERVAL_MS)
}

async function checkForFrontendUpdate(currentSignature: string): Promise<void> {
  if (
    checkInFlight ||
    updateDetected ||
    document.visibilityState !== 'visible'
  ) {
    return
  }

  checkInFlight = true
  lastCheckAt = Date.now()
  try {
    const latestManifest = await fetchLatestFrontendManifest()
    if (!latestManifest || latestManifest.signature === currentSignature) {
      resetPendingFrontendUpdate()
      return
    }

    if (hasNotifiedFrontendRevision(latestManifest.signature)) {
      resetPendingFrontendUpdate()
      return
    }

    const confirmation = advanceFrontendUpdateCandidate(
      pendingUpdateCandidate,
      latestManifest.signature,
      UPDATE_CONFIRMATION_REQUIRED
    )
    pendingUpdateCandidate = confirmation.candidate
    if (!confirmation.confirmed) {
      scheduleFrontendUpdateConfirmation(currentSignature)
      return
    }

    // 版本签名连续稳定后，再确认入口资源已经能从当前域名访问，避免过早刷新导致样式或首屏脚本 404。
    if (!(await areFrontendAssetsAvailable(latestManifest.assetUrls))) {
      scheduleFrontendUpdateConfirmation(currentSignature)
      return
    }

    markFrontendRevisionNotified(latestManifest.signature)
    updateDetected = true
    toast.info(i18next.t('Page updated. Please refresh.'), {
      id: UPDATE_TOAST_ID,
      duration: Infinity,
      action: {
        label: (
          <span className='inline-flex items-center gap-1.5'>
            <HugeiconsIcon
              icon={Refresh01Icon}
              strokeWidth={2}
              aria-hidden='true'
            />
            {i18next.t('Refresh')}
          </span>
        ),
        onClick: reloadLatestFrontend,
      },
      classNames: {
        actionButton:
          '!h-7 !rounded-md !border !border-info/25 !bg-background/75 !px-2.5 !text-xs !font-medium !text-info !shadow-xs hover:!bg-background focus-visible:!ring-2 focus-visible:!ring-info/30 [&_svg]:size-3.5',
      },
    })
  } finally {
    checkInFlight = false
  }
}

export function startFrontendUpdateChecks(): void {
  if (updateChecksStarted || !import.meta.env.PROD) return

  const currentSignature = getFrontendAssetSignature(document)
  if (!currentSignature) return

  updateChecksStarted = true
  lastCheckAt = Date.now()

  const checkIfDue = () => {
    if (Date.now() - lastCheckAt < UPDATE_CHECK_MIN_GAP_MS) return
    void checkForFrontendUpdate(currentSignature)
  }

  window.setInterval(
    () => void checkForFrontendUpdate(currentSignature),
    UPDATE_CHECK_INTERVAL_MS
  )
  window.addEventListener('focus', checkIfDue)
  document.addEventListener('visibilitychange', checkIfDue)
}
