# Synthetic verification

Run `prod-code exec -- sh scripts/verify.sh` on a macOS arm64 node with Go and the Xcode command line tools. The script formats the Go files, runs vet and focused race tests, then builds and loads the shared library with a C caller. The caller uses a synthetic host. No running proxy or provider account is required.

## What the checks cover

- On cold start, the host can choose a permitted candidate. The reply excludes unavailable accounts. A fully blocked set receives a rejection.
- Two synthetic Codex accounts report `X-Codex-Active-Limit: premium`, a primary window of 10,080 minutes and a secondary window of zero minutes. The account with 96% remaining over 161.51 hours wins repeated selections over 67% remaining over 160.32 hours. The C caller tests both the direct and single-provider list forms.
- An old sample keeps its rank until the reset. An account with 81% left for 108 hours, last observed 13 hours ago, wins over a fresh 77% for 148 hours. An old depleted sample still blocks, and a sample dated in the future does not rank.
- While one subscription ranks, an account with no known weekly window gets one request, then again after `stale_seconds`. It ranks normally once observed, and discovery never overrides a higher account priority.
- A host status of `error` does not exclude an offered account in the direct, single-provider list or mixed form. `disabled` does, and a set with every account disabled receives a rejection.
- A different limit on the same credential cannot lift a known block. Models and aliases observed on the same limit share its five-hour constraint.
- Optional affinity is restricted to an eligible account for the same caller, provider, model and session. Missing session metadata leaves the normal ranking in control.
- Tests also cover the 5% switching margin, immediate failover, reset rollover, deterministic ties, reserve, exclusions, priorities, forecasts, host configuration and the separation between public resources and authenticated state.

The C caller uses `dlopen` and the exported initialization function. It exercises registration, configuration, usage notifications, scheduler responses, management routes, malformed messages, buffer ownership and shutdown. Live header delivery, browser rendering and installation on a real proxy are outside these checks.
