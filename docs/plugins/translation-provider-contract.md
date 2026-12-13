# Translation provider plugin execution contract

`translation.provider` contributes one translation provider per contribution.
Translation Runtime plans routes, builds the common prompt, reads configuration
and persistent cache, and delegates upstream execution to the selected plugin.
The managed `aih-gateway` route retains the canonical inference gateway.

## Package layout and discovery

Each first-party package under `plugins/translation-*` is independently
packable: `plugin.json`, `descriptor.json`, `index.js`. Its descriptor is the
single source of truth for operation capabilities and configuration fields.
The release embeds those same bytes, materializes private entry files on demand,
and publishes them with the existing Plugin Host generation mechanism.

Describe requests: `{schemaVersion: 1, kind: "describe"}`. Return the provider
descriptor (ID, label, capabilities, auth, config, metadata). The host validates
the description and rejects identity conflicts before publishing a candidate.
The published generation owns the immutable descriptor and execution binding.
A provider must declare at least one of selection, batch, page, replace.
Streaming capability is independent of supported operations. Language detection
in the UI remains the common local language detector; upstream detection is
not advertised by the migrated packages.

Translate requests contain schemaVersion, kind=translate, provider, model,
operation, text, source, target, glossary, formality, config, messages, maxTokens
and stream. Credentials are scoped to the selected provider and are not sent
to the browser through provider status responses. The Node backend uses the
binary RPC payload for large request/result bodies.

Return a complete `{text, usage?}` for non-streaming translation, or send actual
upstream chunks through awaited `context.emitTranslationDelta(content)` and
return `{done: true, usage?}` after upstream completion. A provider declaring
`streamOptional` may instead return a complete result with no preceding deltas.
A complete result is delivered once, not simulated as incremental model output.
Errors use `{error: {code, status?, retryable?}}`. HTTP failures, cancellations,
partial output and route fallback are handled by the common runner. No third
party hedge/replay after partial output and no separate billing or quota ledger.

OpenAI, Anthropic and OpenAI-compatible packages support `responseMode`:
`auto` (request SSE, accept complete JSON if the upstream returns it),
`stream` (require actual SSE), `complete` (request non-streaming output).
A provider that rejects streaming requests may explicitly select complete;
auto does not retry an upstream request solely to change response mode.

## Migration and credentials

The release-owned identities `aih.bundled.translation.*` are reserved.
Only specs materialized from the compiled release may bind the seven legacy
provider IDs and existing `translation:provider-config:<provider>` records.
No migration rewrites or copies secrets or saved routes. The separately
installable packages use `plugin-<provider>` IDs and owner-scoped configuration.
Previously installed independent packages keep their existing ID and config.
Their changed package versions are 1.1.0. Built-in packages follow the release
lifecycle; separately installed packages follow normal install/enable/disable/
uninstall. A missing host yields an unavailable provider, never an old direct
HTTP adapter fallback. The static release catalog is used for configuration UI
even before the host is ready, not as an executable adapter registry.

Provider settings reads, saves and desktop status reads do not publish a plugin
generation. `executable` describes a live binding (or the Go gateway). An unloaded
release plugin can report `onDemand: true` when its runtime and host entry are
present. This is not proof of execution or connectivity. A translation request
still requires successful plugin admission and a lease on the validated binding.
New clients scope drafts to the provider and `metadata.pluginId`, and send that
owner as `pluginId` when saving. A changed owner returns HTTP 409 without saving.
Requests without this field remain compatible with older clients.

Cache entries bind effective prompt, authorization scope, ordered route chain,
provider configuration snapshot and package content revision. Cache entries
remain valid across a host/server restart with the same bytes/configuration. Release-owned providers share equivalent interactive operations; independently installed providers are scoped to the declared operation, since a plugin may interpret page, replace and selection differently. This intentionally invalidates old independently installed provider cache keys.
A changed package revision or configuration uses a different cache key.
Standalone native execution has its own local cache scope; it does not borrow
another server's management credentials. Managed WebUI, Lingua and clients
using the same master credential can share the server cache.

## Validation

2026-12-01 local isolated AIH Server validation used the old app_kv schema,
eight synthetic records, a loopback upstream for all seven protocols, actual
Node Plugin Host, management and master data-plane HTTP calls, CLI plugin
installation/activation/removal and full server restart. All seven provider
calls succeeded; the old records were unchanged byte-for-byte, and repeated
calls and restarts did not contact upstream. Existing Go regression groups and
server build passed. No commercial credentials or production service used.
Ad-hoc validation script: ignored
`.test-artifacts/translation-migration-20261201/verify.py`.
No independent reviewer was invoked; scoped implementation reviewed locally
against the real runtime and existing regression checks.
