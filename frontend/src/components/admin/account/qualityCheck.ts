import type { AccountListItem, QualityReport } from '@/types'

export interface QualityTarget {
  id: number
  name?: string
  unsupported: boolean
  previous?: QualityReport
}

export function supportsQuality(a: AccountListItem) {
  return a.platform === 'openai' && (a.type === 'oauth' || a.type === 'setup-token') &&
    a.parent_account_id == null && a.extra?.synthetic_ui_test !== true
}

export function qualityTarget(account: AccountListItem): QualityTarget {
  return {
    id: account.id,
    name: account.name,
    unsupported: !supportsQuality(account)
  }
}

export function qualityColor(status: string) {
  switch (status) {
    case 'healthy': return 'text-emerald-600 dark:text-emerald-400'
    case 'degraded': return 'text-red-600 dark:text-red-400'
    case 'inconclusive': return 'text-amber-600 dark:text-amber-400'
    default: return 'text-gray-500 dark:text-gray-400'
  }
}
