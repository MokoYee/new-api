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
import { Code, FileText, Plus, Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'

type EditorProps = {
  value: string
  onChange: (value: string) => void
  disabled?: boolean
}

type CostModelRatioRow = {
  id: number
  model: string
  upstreamModel: string
  ratio: string
}

type StatusCodeMappingRow = {
  id: number
  fromCode: string
  toCode: string
  keywords: string
}

const COST_MODEL_RATIOS_TEMPLATE = [
  { model: 'deepseek-v4', ratio: 0.4 },
  { upstream_model: 'DeepSeek-V4', ratio: 0.4 },
]
const STATUS_CODE_MAPPING_TEMPLATE = {
  '502': {
    code: '400',
    keywords: ['context window', 'exceeds the context'],
  },
}
let rowIdSequence = 0

function nextRowId() {
  rowIdSequence += 1
  return rowIdSequence
}

function parseCostRows(value: string): CostModelRatioRow[] | null {
  if (!value.trim()) return []
  try {
    const parsed = JSON.parse(value)
    if (!Array.isArray(parsed)) return null
    return parsed.map((item) => {
      if (!item || typeof item !== 'object' || Array.isArray(item)) {
        throw new Error('invalid cost ratio row')
      }
      const record = item as Record<string, unknown>
      return {
        id: nextRowId(),
        model: typeof record.model === 'string' ? record.model : '',
        upstreamModel:
          typeof record.upstream_model === 'string'
            ? record.upstream_model
            : '',
        ratio:
          typeof record.ratio === 'number' || typeof record.ratio === 'string'
            ? String(record.ratio)
            : '',
      }
    })
  } catch {
    return null
  }
}

function stringifyCostRows(rows: CostModelRatioRow[]): string {
  const items = rows
    .map((row) => {
      const item: Record<string, unknown> = {}
      const model = row.model.trim()
      const upstreamModel = row.upstreamModel.trim()
      const ratio = Number(row.ratio.trim())
      if (model) item.model = model
      if (upstreamModel) item.upstream_model = upstreamModel
      if (row.ratio.trim() && Number.isFinite(ratio)) item.ratio = ratio
      return item
    })
    .filter((item) => Object.keys(item).length > 0)
  return items.length > 0 ? JSON.stringify(items, null, 2) : ''
}

function parseStatusCodeTarget(value: unknown): string {
  if (typeof value === 'number' && Number.isInteger(value)) return String(value)
  if (typeof value === 'string') return value
  if (!value || typeof value !== 'object' || Array.isArray(value)) return ''
  const record = value as Record<string, unknown>
  for (const key of ['code', 'to', 'mapped_code', 'status_code']) {
    const target = parseStatusCodeTarget(record[key])
    if (target) return target
  }
  return ''
}

function splitKeywords(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((keyword) => keyword.trim())
    .filter(Boolean)
}

function parseStatusCodeKeywords(value: unknown): string[] {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return []
  const record = value as Record<string, unknown>
  const raw = record.keywords ?? record.keyword
  if (typeof raw === 'string') return splitKeywords(raw)
  if (!Array.isArray(raw)) return []
  return raw.flatMap((item) =>
    typeof item === 'string' ? splitKeywords(item) : []
  )
}

function parseStatusRows(value: string): StatusCodeMappingRow[] | null {
  if (!value.trim()) return []
  try {
    const parsed = JSON.parse(value)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null
    }
    return Object.entries(parsed as Record<string, unknown>).map(
      ([fromCode, mapping]) => ({
        id: nextRowId(),
        fromCode,
        toCode: parseStatusCodeTarget(mapping),
        keywords: parseStatusCodeKeywords(mapping).join('\n'),
      })
    )
  } catch {
    return null
  }
}

function stringifyStatusRows(rows: StatusCodeMappingRow[]): string {
  const mapping: Record<string, unknown> = {}
  for (const row of rows) {
    const fromCode = row.fromCode.trim()
    const toCode = row.toCode.trim()
    if (!fromCode || !toCode) continue
    const keywords = splitKeywords(row.keywords)
    mapping[fromCode] = {
      code: toCode,
      ...(keywords.length > 0 ? { keywords } : {}),
    }
  }
  return Object.keys(mapping).length > 0 ? JSON.stringify(mapping, null, 2) : ''
}

export function CostModelRatiosEditor(props: EditorProps) {
  const { t } = useTranslation()
  const initialRows = parseCostRows(props.value)
  const [mode, setMode] = useState<'visual' | 'json'>(
    initialRows === null ? 'json' : 'visual'
  )
  const [rows, setRows] = useState<CostModelRatioRow[]>(initialRows ?? [])
  const [jsonValue, setJsonValue] = useState(props.value)
  const [jsonError, setJsonError] = useState(initialRows === null)

  useEffect(() => {
    if (props.value === jsonValue) return
    setJsonValue(props.value)
    const parsed = parseCostRows(props.value)
    if (parsed === null) {
      setMode('json')
      setJsonError(true)
      return
    }
    setRows(parsed)
    setJsonError(false)
  }, [props.value, jsonValue])

  const syncRows = (nextRows: CostModelRatioRow[]) => {
    const value = stringifyCostRows(nextRows)
    setRows(nextRows)
    setJsonValue(value)
    setJsonError(false)
    props.onChange(value)
  }

  const toggleMode = () => {
    if (mode === 'visual') {
      const value = stringifyCostRows(rows)
      setJsonValue(value)
      props.onChange(value)
      setMode('json')
      return
    }
    const parsed = parseCostRows(jsonValue)
    if (parsed === null) {
      setJsonError(true)
      return
    }
    setRows(parsed)
    setJsonError(false)
    setMode('visual')
  }

  const fillTemplate = () => {
    const value = JSON.stringify(COST_MODEL_RATIOS_TEMPLATE, null, 2)
    const parsed = parseCostRows(value) ?? []
    setRows(parsed)
    setJsonValue(value)
    setJsonError(false)
    props.onChange(value)
  }

  return (
    <div className='space-y-2'>
      <div className='flex items-center gap-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={toggleMode}
          disabled={props.disabled}
        >
          {mode === 'visual' ? (
            <Code className='mr-2 h-4 w-4' />
          ) : (
            <FileText className='mr-2 h-4 w-4' />
          )}
          {mode === 'visual' ? t('JSON Mode') : t('Visual Mode')}
        </Button>
        <Button
          type='button'
          variant='link'
          size='sm'
          className='h-auto p-0'
          onClick={fillTemplate}
          disabled={props.disabled}
        >
          {t('Fill Template')}
        </Button>
      </div>

      {mode === 'json' ? (
        <>
          <Textarea
            value={jsonValue}
            onChange={(event) => {
              setJsonValue(event.target.value)
              setJsonError(false)
              props.onChange(event.target.value)
            }}
            disabled={props.disabled}
            rows={8}
            placeholder={JSON.stringify(COST_MODEL_RATIOS_TEMPLATE, null, 2)}
            className='font-mono text-xs'
          />
          {jsonError && (
            <p className='text-destructive text-sm'>{t('Invalid JSON')}</p>
          )}
        </>
      ) : (
        <div className='space-y-2'>
          {rows.length === 0 ? (
            <div className='text-muted-foreground flex h-24 items-center justify-center rounded-md border border-dashed text-sm'>
              {t('No model cost ratios configured.')}
            </div>
          ) : (
            <div className='space-y-2'>
              <div className='text-muted-foreground hidden grid-cols-[minmax(0,1fr)_minmax(0,1fr)_7rem_2.5rem] gap-2 text-sm font-medium md:grid'>
                <div>{t('Model')}</div>
                <div>{t('Upstream Model')}</div>
                <div>{t('Ratio')}</div>
                <div />
              </div>
              {rows.map((row) => (
                <div
                  key={row.id}
                  className='grid grid-cols-1 gap-2 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_7rem_2.5rem]'
                >
                  <Input
                    value={row.model}
                    onChange={(event) =>
                      syncRows(
                        rows.map((item) =>
                          item.id === row.id
                            ? { ...item, model: event.target.value }
                            : item
                        )
                      )
                    }
                    placeholder={t('Model')}
                    disabled={props.disabled}
                  />
                  <Input
                    value={row.upstreamModel}
                    onChange={(event) =>
                      syncRows(
                        rows.map((item) =>
                          item.id === row.id
                            ? { ...item, upstreamModel: event.target.value }
                            : item
                        )
                      )
                    }
                    placeholder={t('Upstream Model')}
                    disabled={props.disabled}
                  />
                  <Input
                    type='number'
                    min='0'
                    max='10'
                    step='0.000001'
                    value={row.ratio}
                    onChange={(event) =>
                      syncRows(
                        rows.map((item) =>
                          item.id === row.id
                            ? { ...item, ratio: event.target.value }
                            : item
                        )
                      )
                    }
                    placeholder='0.4'
                    disabled={props.disabled}
                  />
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    aria-label={t('Delete')}
                    onClick={() =>
                      syncRows(rows.filter((item) => item.id !== row.id))
                    }
                    disabled={props.disabled}
                    className='h-10 w-10'
                  >
                    <Trash2 className='h-4 w-4' aria-hidden='true' />
                  </Button>
                </div>
              ))}
            </div>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='w-full'
            onClick={() =>
              syncRows([
                ...rows,
                {
                  id: nextRowId(),
                  model: '',
                  upstreamModel: '',
                  ratio: '',
                },
              ])
            }
            disabled={props.disabled}
          >
            <Plus className='mr-2 h-4 w-4' />
            {t('Add Row')}
          </Button>
        </div>
      )}
    </div>
  )
}

export function StatusCodeMappingEditor(props: EditorProps) {
  const { t } = useTranslation()
  const initialRows = parseStatusRows(props.value)
  const [mode, setMode] = useState<'visual' | 'json'>(
    initialRows === null ? 'json' : 'visual'
  )
  const [rows, setRows] = useState<StatusCodeMappingRow[]>(initialRows ?? [])
  const [jsonValue, setJsonValue] = useState(props.value)
  const [jsonError, setJsonError] = useState(initialRows === null)

  useEffect(() => {
    if (props.value === jsonValue) return
    setJsonValue(props.value)
    const parsed = parseStatusRows(props.value)
    if (parsed === null) {
      setMode('json')
      setJsonError(true)
      return
    }
    setRows(parsed)
    setJsonError(false)
  }, [props.value, jsonValue])

  const syncRows = (nextRows: StatusCodeMappingRow[]) => {
    const value = stringifyStatusRows(nextRows)
    setRows(nextRows)
    setJsonValue(value)
    setJsonError(false)
    props.onChange(value)
  }

  const toggleMode = () => {
    if (mode === 'visual') {
      const value = stringifyStatusRows(rows)
      setJsonValue(value)
      props.onChange(value)
      setMode('json')
      return
    }
    const parsed = parseStatusRows(jsonValue)
    if (parsed === null) {
      setJsonError(true)
      return
    }
    setRows(parsed)
    setJsonError(false)
    setMode('visual')
  }

  const fillTemplate = () => {
    const value = JSON.stringify(STATUS_CODE_MAPPING_TEMPLATE, null, 2)
    const parsed = parseStatusRows(value) ?? []
    setRows(parsed)
    setJsonValue(value)
    setJsonError(false)
    props.onChange(value)
  }

  return (
    <div className='space-y-2'>
      <div className='flex items-center gap-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={toggleMode}
          disabled={props.disabled}
        >
          {mode === 'visual' ? (
            <Code className='mr-2 h-4 w-4' />
          ) : (
            <FileText className='mr-2 h-4 w-4' />
          )}
          {mode === 'visual' ? t('JSON Mode') : t('Visual Mode')}
        </Button>
        <Button
          type='button'
          variant='link'
          size='sm'
          className='h-auto p-0'
          onClick={fillTemplate}
          disabled={props.disabled}
        >
          {t('Fill Template')}
        </Button>
      </div>

      {mode === 'json' ? (
        <>
          <Textarea
            value={jsonValue}
            onChange={(event) => {
              setJsonValue(event.target.value)
              setJsonError(false)
              props.onChange(event.target.value)
            }}
            disabled={props.disabled}
            rows={8}
            placeholder={JSON.stringify(STATUS_CODE_MAPPING_TEMPLATE, null, 2)}
            className='font-mono text-xs'
          />
          {jsonError && (
            <p className='text-destructive text-sm'>
              {t('Status code mapping must be a JSON object')}
            </p>
          )}
        </>
      ) : (
        <div className='space-y-2'>
          {rows.length === 0 ? (
            <div className='text-muted-foreground flex h-24 items-center justify-center rounded-md border border-dashed text-sm'>
              {t('No status code mappings configured.')}
            </div>
          ) : (
            <div className='space-y-2'>
              <div className='text-muted-foreground hidden grid-cols-[7rem_7rem_minmax(0,1fr)_2.5rem] gap-2 text-sm font-medium md:grid'>
                <div>{t('Original Code')}</div>
                <div>{t('Mapped Code')}</div>
                <div>{t('Keywords')}</div>
                <div />
              </div>
              {rows.map((row) => (
                <div
                  key={row.id}
                  className='grid grid-cols-1 gap-2 md:grid-cols-[7rem_7rem_minmax(0,1fr)_2.5rem]'
                >
                  <Input
                    value={row.fromCode}
                    onChange={(event) =>
                      syncRows(
                        rows.map((item) =>
                          item.id === row.id
                            ? { ...item, fromCode: event.target.value }
                            : item
                        )
                      )
                    }
                    placeholder='502'
                    inputMode='numeric'
                    disabled={props.disabled}
                  />
                  <Input
                    value={row.toCode}
                    onChange={(event) =>
                      syncRows(
                        rows.map((item) =>
                          item.id === row.id
                            ? { ...item, toCode: event.target.value }
                            : item
                        )
                      )
                    }
                    placeholder='400'
                    inputMode='numeric'
                    disabled={props.disabled}
                  />
                  <Textarea
                    value={row.keywords}
                    onChange={(event) =>
                      syncRows(
                        rows.map((item) =>
                          item.id === row.id
                            ? { ...item, keywords: event.target.value }
                            : item
                        )
                      )
                    }
                    placeholder={t('Each line represents one keyword')}
                    rows={2}
                    disabled={props.disabled}
                    className='min-h-10 resize-y'
                  />
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    aria-label={t('Delete')}
                    onClick={() =>
                      syncRows(rows.filter((item) => item.id !== row.id))
                    }
                    disabled={props.disabled}
                    className='h-10 w-10'
                  >
                    <Trash2 className='h-4 w-4' aria-hidden='true' />
                  </Button>
                </div>
              ))}
            </div>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='w-full'
            onClick={() =>
              syncRows([
                ...rows,
                {
                  id: nextRowId(),
                  fromCode: '',
                  toCode: '',
                  keywords: '',
                },
              ])
            }
            disabled={props.disabled}
          >
            <Plus className='mr-2 h-4 w-4' />
            {t('Add Row')}
          </Button>
        </div>
      )}
    </div>
  )
}
