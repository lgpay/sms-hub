import type { Device, Message, SimInfo } from '../types'

const CONTEXT_BEFORE =
  /(?:验证码|校验码|动态码|确认码|安全码|随机码|激活码|登录码|取件码|code|otp|pin|passcode|verification)[^0-9a-zA-Z\n]{0,14}?(\d{4,8})\b/i
const CONTEXT_AFTER =
  /\b(\d{4,8})[^0-9\n]{0,12}?(?:验证码|校验码|动态码|确认码|安全码|is your|verification code|one-time)/i
const STANDALONE_DIGITS = /(?:^|[^\d])(\d{4,8})(?=$|[^\d])/g

/**
 * Extracts a likely 4-8 digit OTP/verification code from SMS body, prioritizing keyword context.
 */
export function extractVerificationCode(body: string): string | null {
  if (!body) return null

  const m1 = body.match(CONTEXT_BEFORE)
  if (m1?.[1]) return m1[1]

  const m2 = body.match(CONTEXT_AFTER)
  if (m2?.[1]) return m2[1]

  for (const match of body.matchAll(STANDALONE_DIGITS)) {
    const code = match[1]
    const idx = match.index ?? 0
    const afterChar = body[idx + match[0].length] ?? ''
    const beforeChar = idx > 0 ? body[idx] : ''
    // Skip dates like 2026-12-07 or 2026年, times like 16:00, and amounts/durations
    if ('年月日-/.:：元块点分秒'.includes(afterChar)) continue
    if (beforeChar === '-' && code.length === 4) continue
    if (/^(19|20)\d{2}$/.test(code) && body.includes(code + '年')) continue
    // Prefer 4 or 6 digit standalone tokens if text is short or looks automated
    if (code.length >= 4 && code.length <= 8) {
      return code
    }
  }
  return null
}

export function formatTime(ms: number): string {
  if (!ms) return '-'
  const d = new Date(ms)
  const pad = (n: number) => String(n).padStart(2, '0')
  const now = new Date()
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate()
  if (sameDay) {
    return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
  }
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function formatFullTime(ms: number): string {
  if (!ms) return '-'
  const d = new Date(ms)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(
    d.getHours()
  )}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export function formatSimBadge(sim: SimInfo): string {
  const label = sim.alias?.trim() || sim.carrier?.trim() || sim.number?.trim()
  return label ? `SIM${sim.slot} · ${label}` : `SIM${sim.slot}`
}

export function formatMessageSim(msg: Message, devicesById: Map<string, Device>): string {
  const slotPart = msg.slot > 0 ? `SIM${msg.slot}` : 'SIM?'
  const dev = devicesById.get(msg.device_id)
  const simFromDev = dev?.sims.find((s) => s.slot === msg.slot)
  const alias = msg.sim_alias?.trim() || simFromDev?.alias?.trim() || ''
  const carrier = msg.carrier?.trim() || simFromDev?.carrier?.trim() || simFromDev?.number?.trim() || ''
  const label = alias || carrier
  return label ? `${slotPart} · ${label}` : slotPart
}

export async function copyToClipboard(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const el = document.createElement('textarea')
    el.value = text
    el.style.position = 'fixed'
    el.style.opacity = '0'
    document.body.appendChild(el)
    el.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(el)
    return ok
  }
}
