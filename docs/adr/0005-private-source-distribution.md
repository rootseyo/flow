# 0005. Private source and self-hosted binary distribution

Accepted 2026-11-25. Supersedes the Apache-2.0 licensing statement of earlier phases.

BrightFlow's core is closed source. The repository stays private and customers receive a Docker image that contains only the static Go binary with embedded frontend assets, CA certificates from the distroless base, and licence notices. Source files, tests, internal documents, source maps, `.git`, `.env` files and build credentials are excluded by the multi-stage build (the final stage copies one binary and three notice files). Vite does not emit source maps.

Nothing had been published or distributed under Apache-2.0 (no commits, no remote), so no previously granted rights are affected. LICENSE now states "all rights reserved" and that the intended free personal and internal-business use is pending legal review; no commercial licence is issued until that review ends. Third-party notices remain in the image under /licenses.

BrightFlow imposes no user, workflow or execution limits, sends no telemetry and needs no licence server or BrightNetworks service at runtime. Operational protections (worker concurrency, API rate limits, timeouts) remain.

A compiled binary can be reverse engineered; distribution choices do not assume otherwise. A connector SDK (pkg/connector) is kept free of internal imports so it can be published separately if BrightNetworks decides to.
