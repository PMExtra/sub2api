import type { GroupPlatform } from '@/types'
import { CLAUDE_CODE_PROMPT_CACHE_ENV } from '@/utils/claudeCodeConfig'
import { buildCodexApiKeyAuthConfig } from '@/utils/codexAuthConfig'
import { getCodexDefaultModel } from '@/constants/codexConfig'
import { buildOpenAICodexConfig } from '@/utils/openaiCodexConfig'

export type CcSwitchClientType = 'claude' | 'gemini' | 'codex-http' | 'codex-websocket'

export interface CcSwitchImportConfig {
  app: string
  endpoint: string
  model?: string
}

export interface CcSwitchImportDeeplinkInput {
  baseUrl: string
  platform?: GroupPlatform | null
  codexConfigDefaultModel?: string
  codexConfigReviewModel?: string
  clientType: CcSwitchClientType
  providerName: string
  apiKey: string
  usageScript: string
}

/**
 * Balance query CC Switch runs against the imported provider. CC Switch fills
 * `{{baseUrl}}` with the provider's base URL as stored — Codex and Grok imports
 * carry a trailing `/v1` (see `withV1Endpoint`), Claude ones do not, and users
 * may edit it either way afterwards — then evaluates the script, so the URL
 * strips an existing `/v1` instead of blindly appending one (`/v1/v1/usage`
 * is a 404 and CC Switch shows "query failed").
 */
export const CC_SWITCH_USAGE_SCRIPT = `({
    request: {
      url: "{{baseUrl}}".replace(/\\/+$/, "").replace(/\\/v1$/, "") + "/v1/usage",
      method: "GET",
      headers: { "Authorization": "Bearer {{apiKey}}" }
    },
    extractor: function(response) {
      const remaining = response?.remaining ?? response?.quota?.remaining ?? response?.balance;
      const unit = response?.unit ?? response?.quota?.unit ?? "USD";
      return {
        isValid: response?.is_active ?? response?.isValid ?? true,
        remaining,
        unit
      };
    }
  })`

function withV1Endpoint(baseUrl: string): string {
  const normalizedBaseUrl = baseUrl.replace(/\/+$/, '')
  return normalizedBaseUrl.endsWith('/v1') ? normalizedBaseUrl : `${normalizedBaseUrl}/v1`
}

function withoutTrailingSlashes(baseUrl: string): string {
  return baseUrl.replace(/\/+$/, '')
}

export function resolveCcSwitchImportConfig(
  platform: GroupPlatform | undefined | null,
  clientType: CcSwitchClientType,
  baseUrl: string,
  codexConfigDefaultModel?: string
): CcSwitchImportConfig {
  const configuredModel = codexConfigDefaultModel?.trim()
  switch (platform || 'anthropic') {
    case 'antigravity':
      return {
        app: clientType === 'gemini' ? 'gemini' : 'claude',
        endpoint: `${baseUrl.replace(/\/+$/, '')}/antigravity`
      }
    case 'openai':
      return {
        app: 'codex',
        // CC Switch's Codex provider appends the OpenAI-compatible path itself.
        // Passing /v1 here can make the client request /v1/v1/....
        endpoint: withoutTrailingSlashes(baseUrl),
        model: configuredModel || getCodexDefaultModel('openai')
      }
    case 'composite':
      // Composite keys serve /v1/messages, /v1/responses and /v1beta, so the
      // client chosen in the import dialog decides the CC Switch app.
      if (clientType === 'gemini') {
        return {
          app: 'gemini',
          endpoint: baseUrl
        }
      }
      if (clientType === 'codex-http' || clientType === 'codex-websocket') {
        return {
          app: 'codex',
          endpoint: withoutTrailingSlashes(baseUrl),
          model: configuredModel || getCodexDefaultModel('composite')
        }
      }
      return {
        app: 'claude',
        endpoint: baseUrl
      }
    case 'gemini':
      return {
        app: 'gemini',
        endpoint: baseUrl
      }
    case 'grok':
      return {
        app: 'grokbuild',
        endpoint: withV1Endpoint(baseUrl),
        model: configuredModel || getCodexDefaultModel('grok')
      }
    default:
      return {
        app: 'claude',
        endpoint: baseUrl
      }
  }
}

export function buildCcSwitchImportDeeplink(input: CcSwitchImportDeeplinkInput): string {
  const config = resolveCcSwitchImportConfig(
    input.platform,
    input.clientType,
    input.baseUrl,
    input.codexConfigDefaultModel
  )
  const entries: [string, string][] = [
    ['resource', 'provider'],
    ['app', config.app],
    ['name', input.providerName],
    ['homepage', input.baseUrl],
    ['endpoint', config.endpoint],
    ['apiKey', input.apiKey],
    ['configFormat', 'json'],
    ['usageEnabled', 'true'],
    ['usageScript', btoa(input.usageScript)],
    ['usageAutoInterval', '30']
  ]

  if (config.model) {
    entries.splice(2, 0, ['model', config.model])
  }

  let payload: string | undefined
  if (config.app === 'claude') {
    payload = JSON.stringify({
      env: {
        ...CLAUDE_CODE_PROMPT_CACHE_ENV,
        CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1'
      }
    })
  } else if (config.app === 'codex') {
    const supportsWebsockets = input.clientType === 'codex-http' || input.clientType === 'codex-websocket'
      ? input.clientType === 'codex-websocket'
      : undefined
    const codexConfig = input.platform === 'openai'
      ? buildOpenAICodexConfig({
          target: 'ccswitch',
          baseUrl: config.endpoint,
          model: config.model,
          reviewModel: input.codexConfigReviewModel?.trim(),
          apiKey: input.apiKey,
          authMode: 'api-key',
          supportsWebsockets
        })
      : `model_provider = "sub2api"
${config.model ? `model = ${JSON.stringify(config.model)}\n` : ''}web_search = "live"

[model_providers.sub2api]
name = "Sub2API"
base_url = ${JSON.stringify(config.endpoint)}
wire_api = "responses"
${supportsWebsockets === undefined ? '' : `supports_websockets = ${supportsWebsockets}\n`}${buildCodexApiKeyAuthConfig(input.apiKey)}
`
    payload = JSON.stringify({ config: codexConfig })
  }

  if (payload !== undefined) {
    const bytes = new TextEncoder().encode(payload)
    entries.push(['config', btoa(Array.from(bytes, (byte) => String.fromCharCode(byte)).join(''))])
  }

  return `ccswitch://v1/import?${new URLSearchParams(entries).toString()}`
}
