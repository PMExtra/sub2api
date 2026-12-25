import { buildCodexModelCatalogUrl } from '@/api/codex'
import { buildCodexApiKeyAuthConfig } from './codexAuthConfig'
import { formatCodexReasoningEffortTomlLine } from './codexCatalogConfig'

interface OpenAICodexOptions {
  target: 'guide' | 'ccswitch'
  baseUrl: string
  model?: string
  reviewModel?: string
  apiKey: string
  authMode: 'api-key' | 'legacy'
  supportsWebsockets?: boolean
  localCatalogPath?: string
  reasoningEffort?: string | null
}

export function buildOpenAICodexConfig(options: OpenAICodexOptions): string {
  const { baseUrl, model, reviewModel, apiKey, authMode, supportsWebsockets, localCatalogPath } = options
  const isGuide = options.target === 'guide'
  const provider = isGuide ? 'OpenAI' : 'sub2api'
  const lines = [`model_provider = "${provider}"`]
  if (model) lines.push(`model = ${JSON.stringify(model)}`)
  if (reviewModel) lines.push(`review_model = ${JSON.stringify(reviewModel)}`)
  lines.push('web_search = "live"')
  const effort = formatCodexReasoningEffortTomlLine(options.reasoningEffort ?? null)
  if (effort) lines.push(effort.trimEnd())
  if (localCatalogPath) lines.push(`model_catalog_json = ${JSON.stringify(localCatalogPath)}`)
  // Importing a provider should leave the user's sandbox permissions intact.
  if (isGuide) lines.push('', '[sandbox_workspace_write]', 'network_access = true')

  lines.push(
    '',
    `[model_providers.${provider}]`,
    `name = "${isGuide ? 'OpenAI' : 'Sub2API'}"`,
    `base_url = ${JSON.stringify(baseUrl)}`
  )
  if (!localCatalogPath) {
    lines.push(`model_catalog_url = ${JSON.stringify(buildCodexModelCatalogUrl(baseUrl))}`)
  }
  lines.push('wire_api = "responses"')
  if (supportsWebsockets !== undefined) lines.push(`supports_websockets = ${supportsWebsockets}`)
  lines.push(
    authMode === 'api-key' ? buildCodexApiKeyAuthConfig(apiKey) : 'requires_openai_auth = true',
    '',
    '[features]'
  )
  if (!localCatalogPath) lines.push('api_key_model_discovery = true')
  if (authMode === 'api-key') lines.push('image_generation = true')
  if (supportsWebsockets) lines.push('responses_websockets_v2 = true')
  lines.push('goals = true')
  return lines.join('\n')
}
