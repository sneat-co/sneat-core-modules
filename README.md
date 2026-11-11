# Sneat Core Modules

Sneat Core Modules is an active Go repository of foundational backend modules—authentication, users, spaces, contacts, invitations, and shared infrastructure—for Sneat platform applications. Sneat-Go wires these modules into the deployable backend.

[![Go CI](https://github.com/sneat-co/sneat-core-modules/actions/workflows/ci.yml/badge.svg)](https://github.com/sneat-co/sneat-core-modules/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/sneat-co/sneat-core-modules)](https://goreportcard.com/report/github.com/sneat-co/sneat-core-modules)

<!-- dev-approach:v1 -->
## Our approach to development

We build with our own tooling:

- **[SpecScore](https://specscore.md)** — specify requirements as `SpecScore.md` artifacts
- **[SpecStudio](https://specscore.studio)** — author & manage specs across their lifecycle
- **[inGitDB](https://ingitdb.com)** — store structured data in Git where applicable
- **[DALgo](https://dalgo.io)** — data access layer for Go
- **[cover100.dev](https://cover100.dev)** — drive toward 100% test coverage
- **[DataTug](https://datatug.io)** — query & explore data
<!-- /dev-approach -->

## Core modules for Sneat apps:

- [auth](./auth) - authentication, SSO, and account identity guard policy
- [contactus](./contactus) - contacts management
- [spaceus](./spaceus) - spaces management
- [userus](./userus) - users management

## Specifications & Architecture
- [Native Account Identity Guard Spec](./docs/specs/native_account_identity_guard.md) — T07 bounded slice documentation for external UID reservation enforcement.
