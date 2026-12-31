# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.4.0] - 2027-01-02

### Changed

- Build with Go 1.27. macOS binaries now officially require macOS 13 Ventura or
  later. On macOS, setting `SSL_CERT_FILE` or `SSL_CERT_DIR` now makes Go trust
  only those certificates instead of also consulting the system Keychain. If you
  trust your controller's certificate through the Keychain and also have either
  variable set, unset it or run with `GODEBUG=x509sslcertoverrideplatform=0` to
  restore the previous behavior (#440)
- Update the MCP SDK from mcp-go v0.57.0 to v1.9.0, adding support for the
  2026-07-28 MCP protocol revision, including `server/discover` and the new
  response metadata. Clients on older protocol revisions continue to connect
  through the legacy initialize handshake. The available tools and their
  parameters are unchanged; `tools/list` no longer includes an empty
  `"annotations": {}` for each tool in eager mode (#231, #265, #322, #450, #535,
  #553, #564, #573, #577)
- Limit how long the server waits after a client disconnects. As in v0.3.1, tool
  calls the server has already received still finish, for example when requests
  are piped into it. It now cancels what is left and exits once two minutes pass
  without a reply, so a controller that stops responding can't keep the server
  running (#589)
- Update the container base image to Alpine 3.25, along with GitHub Actions and
  development tooling, and automate dependency updates and their evaluation

### Removed

- Remove Intel Mac (`x86_64-darwin`) support from the Nix flake, because nixpkgs
  26.11 no longer supports it. `nix run github:claytono/go-unifi-mcp` and
  `nix profile install github:claytono/go-unifi-mcp` no longer work on Intel
  Macs; use Homebrew or the `go-unifi-mcp_darwin_amd64.tar.gz` release archive
  instead (#437)

### Fixed

- Fix the last request being ignored when the input ends without a trailing
  newline. For example, `printf '%s' "$REQUESTS" | go-unifi-mcp` now answers
  every request instead of dropping the final one (#450, #589)

### Security

- Build release binaries and container images with Go 1.27.5. The v0.3.1
  binaries were built with Go 1.26.1, and `govulncheck` now lists 29 known
  vulnerabilities in the Go standard library code they can call, mostly in the
  HTTP, TLS and certificate handling used to talk to the UniFi controller. It
  lists none for this release. Updating is recommended
- Update `golang.org/x/text` to v0.39.0 for CVE-2026-56852, an infinite loop on
  invalid UTF-8 input. This server does not include the module's affected
  package, so v0.3.1 was not exposed through this dependency (#585)

## [0.3.1] - 2026-07-24

### Fixed

- Fix panic handling so unexpected failures from the underlying go-unifi client
  or generated handlers return MCP errors instead of terminating the current
  connection. Direct eager tools and lazy `execute` calls now recover at the MCP
  handler boundary, while lazy `batch` calls recover inside each parallel
  worker, report an error only for the failing item, preserve successful sibling
  results, and allow later requests to continue. For example, a panic such as
  `reflect: Bad field type []string` now returns a
  `panic recovered in <tool> tool handler` error instead of taking down the
  server (#148, #172)

### Changed

- Update the MCP runtime, GitHub Actions, and development validation tooling,
  and use the default Codex reasoning configuration for Renovate evaluations

## [0.3.0] - 2026-07-15

### Added

- Add 10 tools from go-unifi v1.11.2, expanding eager mode from 242 to 252
  tools. Content filtering can now be listed, created, updated, and deleted with
  `list_content_filtering`, `create_content_filtering`,
  `update_content_filtering`, and `delete_content_filtering`, including
  allow/block lists, category selection, safe-search providers, client and
  network targeting, and schedules. New get/update tool pairs also expose mDNS,
  roaming assistant, and traffic-flow settings (#126)

### Changed

- Update generated UniFi schemas to go-unifi v1.11.2, adding current controller
  fields such as network member groups, mDNS proxy configuration, radio presets,
  high-priority devices, and expanded WAN interface support (#126)
- Update the MCP runtime, Go and Nix toolchains, container base image,
  development dependencies, and GitHub Actions used for building and publishing
  releases (#67–#123)
- Improve Renovate evaluation and fixed-output Nix hash repair so dependency
  updates can be reviewed and regenerated more reliably (#122, #124)

## [0.2.0] - 2026-02-03

### Added

- Add automatic ID reference resolution for tool responses — list, get, create,
  and update tools now resolve opaque `_id` fields to human-readable `_name`
  siblings using per-request caching. For example,
  `"network_id": "609fbf24e3ae433962e000de"` becomes
  `"network_id": "609fbf24e3ae433962e000de", "network_name": "IOT"`. Resolution
  is on by default; pass `"resolve": false` to disable (#63)
- Add configurable log level via `UNIFI_LOG_LEVEL` environment variable,
  defaulting to `error` to prevent go-unifi INFO messages from breaking piped
  JSON workflows (#62)
- Add `filter`, `fields`, and `search` post-processing parameters to all list
  operations for client-side filtering. `filter` supports exact match, contains,
  and regex operators (e.g. `"filter": {"name": {"contains": "office"}}`).
  `fields` projects the response to specific keys (e.g.
  `"fields": ["name", "ip"]`). `search` does a full-text search across all
  string values (#61)

### Changed

- Pin and update GitHub Actions dependencies

## [0.1.1] - 2026-01-30

### Added

- `--help` and `--version` CLI flags
- Automatic publishing to MCP Registry on release

## [0.1.0] - 2026-01-29

### Added

- MCP server for UniFi Network Controller with 240+ auto-generated tools
- Lazy mode with 3 meta-tools (tool_index, execute, batch) for LLM-friendly
  operation
- Eager mode exposing all tools directly for MCP clients that handle large tool
  sets
- Docker multi-arch images (linux/amd64, linux/arm64) published to ghcr.io
- Homebrew tap install via `brew install claytono/tap/go-unifi-mcp`
- Nix flake support for reproducible builds and installation
- Pre-built binaries for linux and macOS (amd64 and arm64)
- Configurable site selection and authentication via environment variables

[Unreleased]: https://github.com/claytono/go-unifi-mcp/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/claytono/go-unifi-mcp/releases/tag/v0.4.0
[0.3.1]: https://github.com/claytono/go-unifi-mcp/releases/tag/v0.3.1
[0.3.0]: https://github.com/claytono/go-unifi-mcp/releases/tag/v0.3.0
[0.2.0]: https://github.com/claytono/go-unifi-mcp/releases/tag/v0.2.0
[0.1.1]: https://github.com/claytono/go-unifi-mcp/releases/tag/v0.1.1
[0.1.0]: https://github.com/claytono/go-unifi-mcp/releases/tag/v0.1.0
