import { z } from 'zod'

// 服务端仍执行最终校验；此处给管理员即时反馈，回调地址不做自动归一化。
function validURL(value: string) {
  try {
    const url = new URL(value)
    return (
      !url.username &&
      !url.password &&
      !url.hash &&
      (url.protocol === 'https:' ||
        (url.protocol === 'http:' &&
          ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)))
    )
  } catch {
    return false
  }
}
export const clientSchema = z.object({
  name: z.string().trim().min(1).max(128),
  description: z.string().max(2000),
  homepage: z
    .string()
    .max(2048)
    .refine((value) => !value || validURL(value)),
  logo_url: z
    .string()
    .max(2048)
    .refine((value) => !value || validURL(value)),
  callbacks: z.string().refine((value) => {
    const urls = value.split('\n').filter(Boolean)
    return (
      urls.length > 0 &&
      urls.length <= 10 &&
      new Set(urls).size === urls.length &&
      urls.every((raw) => {
        if (!validURL(raw) || /[\s*]/.test(raw)) return false
        const url = new URL(raw)
        return !['code', 'state', 'iss', 'error'].some((key) =>
          url.searchParams.has(key)
        )
      })
    )
  }, 'Register exact HTTPS callback URLs, one per line'),
  enabled: z.boolean(),
  allow_personal_token: z.boolean(),
})
export type ClientFormValues = z.infer<typeof clientSchema>
