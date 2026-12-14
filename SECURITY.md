# Security Policy

## Supported Versions

During the v0 alpha phase, security fixes are provided **only for the latest alpha release**. Older pre-releases and unpublished development snapshots are not supported.

| Version | Supported |
| --- | --- |
| Latest `v0.1.0-alpha.x` | Yes |
| Older pre-releases / snapshots | No |

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues or pull requests.**

Report vulnerabilities privately through **GitHub Private Vulnerability Reporting**:

- <https://github.com/linuxsong/ambi/security/advisories/new>

*(GitHub Private Vulnerability Reporting is enabled when the repository becomes public with `v0.1.0-alpha.1`.)*

To help us reproduce and assess the issue quickly, please include:

- The affected `ambi` version (`go list -m github.com/linuxsong/ambi`) and Go version (`go version`).
- Target operating system, architecture, and windowing/GPU backend (if applicable).
- Minimal reproduction steps or a proof-of-concept test.
- Potential security impact and any suggested mitigation.

## Response & Disclosure Policy

`ambi` is maintained on a best-effort schedule during v0 alpha:

- **Initial acknowledgement**: We aim to acknowledge private reports within **7 days**.
- **Coordination**: Triage, root-cause confirmation, and fix review take place inside the private GitHub Security Advisory.
- **Release & disclosure**: Fixes are shipped in the next alpha release (with `retract` directives added to `go.mod` when warranted), and the advisory is published once the fix is available.
- No bug bounty program is currently offered.

## Scope & Upstream Native Dependencies

### In Scope

- Public Go packages (`ui`, `agent`, `chart`) and native platform/rendering bindings in this repository.
- Dependency integrity and packaging tools (`cmd/ambi-dependencies`, `cmd/ambi-bundle`, `internal/nativedeps`).
- Agent protocol v2 security boundaries (`Private()`, `Secure()`, capability enforcement, and Unix socket / Windows `AF_UNIX` DACL permission checks).

### Upstream Native Libraries

Please report vulnerabilities in upstream libraries to their respective upstream security teams. Report issues in how `ambi` fetches, packages, or loads them through the private channel above.

- **Bundled libraries.** `internal/nativedeps` pins versions and SHA-256 digests for `wgpu-native`, AccessKit, and the Windows loader `WebView2Loader.dll`. After upstream fixes, `ambi` updates these pins and publishes a release. Application developers must rebuild and redistribute affected bundles. See [Packaging and distribution](docs/GUIDE.md#packaging-and-distribution).
- **Linux WebView.** `v0.1.0-alpha.1` loads WPE WebKit (WPEPlatform 2.54.3+) on demand from the target system. The system administrator or distributor supplies and updates this runtime.
- **Windows WebView.** The bundled loader locates the separately installed Microsoft Edge WebView2 Runtime. Browser engine fixes require updating that runtime on the target system. See [WebView requirements](docs/GUIDE.md#webview) for both platforms.

### Application Signing

`ambi` does not sign user applications or distribute pre-signed application binaries. Code signing, notarization, and distribution trust remain the responsibility of each application developer (see [Packaging and distribution](docs/GUIDE.md#packaging-and-distribution)).
