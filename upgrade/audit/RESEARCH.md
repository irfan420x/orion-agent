# Comparative research • six pinned primary sources

Read on 21 December 2026. References below identify exact GitHub snapshots. Architectural lessons are proposals for Orion. Runtime, permission defaults beyond the cited interface, measured savings, Bengali quality and comparative success rates are **UNVERIFIED**. Public Hermes is a reference. The owner's private Hermes configuration was not examined.

## NousResearch/hermes-agent • [MIT](https://github.com/NousResearch/hermes-agent/blob/d8b84ac3e27ad97c93386cae9b016ed854d7757e/LICENSE#L1-L10)

[d8b84ac3e27ad97c93386cae9b016ed854d7757e](https://github.com/NousResearch/hermes-agent/blob/d8b84ac3e27ad97c93386cae9b016ed854d7757e/tools/browser_tool.py#L1-L11) The old browser tool is a compatibility stub. [Active entry point](https://github.com/NousResearch/hermes-agent/blob/d8b84ac3e27ad97c93386cae9b016ed854d7757e/tools/browser_use_cli.py#L1-L37) resolves browser sessions through a Browser Use CLI harness over CDP. Adapt centralized session lifecycle and lease ownership. Keep narrow actions and typed postconditions in Go. Reject passing unconstrained execution through a generic approval. Compare round trips and returned bytes on the same DDG fixture. No proof here of redaction being disabled.

## openclaw/openclaw • [MIT](https://github.com/openclaw/openclaw/blob/b9066bed9f285fab07b7a38c0787bd119b719a1d/LICENSE#L1-L10)

[b9066bed9f285fab07b7a38c0787bd119b719a1d](https://github.com/openclaw/openclaw/blob/b9066bed9f285fab07b7a38c0787bd119b719a1d/docs/tools/browser.md#L11-L15) Managed Chromium-family profiles and explicit attachment to an existing personal session are distinct. [CLI](https://github.com/openclaw/openclaw/blob/b9066bed9f285fab07b7a38c0787bd119b719a1d/docs/cli/browser.md#L10-L25) separates lifecycle, tabs and observations. Adopt an isolated default and explicit attach. Verify target identity on each read. Restrict profile changes to the owner. Request only the relevant subtree. Reject silent use of the personal profile.

## cline/cline • [Apache-2.0](https://github.com/cline/cline/blob/9989d14323e87ca176c90916100e9437751b9129/LICENSE#L1-L10)

[9989d14323e87ca176c90916100e9437751b9129](https://github.com/cline/cline/blob/9989d14323e87ca176c90916100e9437751b9129/docs/sdk/tools.mdx#L117-L137) The SDK exposes tool policies and describes permissive treatment of unlisted tools. [Policy examples](https://github.com/cline/cline/blob/9989d14323e87ca176c90916100e9437751b9129/docs/sdk/guides/permission-handling.mdx#L7-L34). Adapt visibility and run permission as separate decisions. Offer only applicable schemas, deny unclassified mutations and verify file edits by scoped diff. A checkpoint cannot undo remote billing. Native desktop and browser guarantees from this SDK page remain UNVERIFIED.

## browser-use/browser-use • [MIT](https://github.com/browser-use/browser-use/blob/68dd14f0b5203a086dac0f50acee6b3322e4bd7f/LICENSE#L1-L10)

[68dd14f0b5203a086dac0f50acee6b3322e4bd7f](https://github.com/browser-use/browser-use/blob/68dd14f0b5203a086dac0f50acee6b3322e4bd7f/skills/browser-use/SKILL.md#L45-L71) The skill describes CDP, tab handoff, accessibility inspection and screenshot evidence. Adopt explicit handoff and retained deliverable tabs. Adapt full-tree inspection into local role filtering. Return compact evidence and require independent state readback. Reject unconditional screenshot retention for sensitive pages. A skill instruction is not an enforced approval boundary.

## browserbase/stagehand • [MIT](https://github.com/browserbase/stagehand/blob/ac32c0fec8a0cd1484cb4a1e66cc012c47da709d/LICENSE#L1-L10)

[ac32c0fec8a0cd1484cb4a1e66cc012c47da709d](https://github.com/browserbase/stagehand/blob/ac32c0fec8a0cd1484cb4a1e66cc012c47da709d/README.md#L64-L84) The example separates locating a field from supplying its value and uses schema-bound extraction. Adopt observe, approve, act and read back as distinct phases. Cache a locator recipe within one document generation. Invalidate on rerender or navigation. A parsed field may be stale or refer to the wrong account. Require a matching principal and postcondition. No inference of automatic authorization.

## microsoft/playwright-mcp • [Apache-2.0](https://github.com/microsoft/playwright-mcp/blob/8725bb0ab6791d126c60561ba9c78b2782fe7779/LICENSE#L1-L10)

[8725bb0ab6791d126c60561ba9c78b2782fe7779](https://github.com/microsoft/playwright-mcp/blob/8725bb0ab6791d126c60561ba9c78b2782fe7779/README.md#L3-L12) Accessibility-based browser operations and the CLI versus MCP context trade-off are explicit. [Options](https://github.com/microsoft/playwright-mcp/blob/8725bb0ab6791d126c60561ba9c78b2782fe7779/README.md#L417-L458) include connection, browser permissions and isolation. Adopt stable local references and isolated fixtures. Adapt large snapshots to deltas. Keep OS and business approvals separate from browser API permissions. Reject always loading every schema.

## Adoption controls

Design independently. No third-party source vendored. If later distributing MIT code retain copyright and permission notices. For Apache-2.0 review section 4 for license copy, modification markings, notices and applicable NOTICE material. Check each imported component and hosted service separately. These labels describe the checked root licenses.

Proposed comparison protocol — fix site fixture version, goal, locale, model where supported, browser version, cold/warm state and independent observer. Compare verified completions, wrong effects, owner interruptions, token distribution, paid retries and screenshot exposure. Mark unavailable integrations unsupported. Run Bengali paraphrases, mixed English UI labels and explicit memory refusal. Report matched pairs only. No evidence of superiority until this experiment runs.

## Additional controls worth porting

- Hermes [image budget](https://github.com/NousResearch/hermes-agent/blob/d8b84ac3e27ad97c93386cae9b016ed854d7757e/tools/browser_use_cli.py#L335-L350) and [approval coverage](https://github.com/NousResearch/hermes-agent/blob/d8b84ac3e27ad97c93386cae9b016ed854d7757e/tools/browser_use_cli.py#L995-L1024) suggest testing the actual bytes shown and approved. Reject execution if reviewed input changed. Compare local evidence sizes before vision.
- Cline [historical release](https://github.com/cline/cline/blob/a22fc10a722ecd0ec95a9856c6f0774e5263dde6/README.md#L37-L56) describes browser screenshot and console feedback plus task and request cost tracking. Adapt per-request cost inspection to CLI diagnostics, use screenshots only when semantic evidence is insufficient. Current parity with this older release is UNVERIFIED.
- Stagehand [hosted cache example](https://github.com/browserbase/stagehand/blob/ac32c0fec8a0cd1484cb4a1e66cc012c47da709d/README.md#L344-L355) motivates counting cache hits separately. Do not reuse cached mutable account state or assume that hosted pricing applies locally.
- Playwright MCP [security warning](https://github.com/microsoft/playwright-mcp/blob/8725bb0ab6791d126c60561ba9c78b2782fe7779/README.md#L899) and [optional assertions](https://github.com/microsoft/playwright-mcp/blob/8725bb0ab6791d126c60561ba9c78b2782fe7779/README.md#L1691-L1725) support separating test oracles from security policy. Visibility is a useful predicate for UI state and insufficient on its own for cancellation.
