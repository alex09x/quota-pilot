# Quota Pilot

Quota Pilot selects eligible Codex and Claude accounts for CLIProxyAPI v8.1.19. The Go plugin uses the native C ABI on macOS arm64.

Quota Pilot chooses one eligible account per provider and model. Within the highest configured priority, the score is the remaining weekly percentage divided by hours until reset. An account with 96% left for 161.51 hours scores 0.594 points per hour. It wins over 67% for 160.32 hours (0.418). With more distant resets, 30% for 12 hours beats 90% for 120 hours.

A challenger at the same priority must beat the current winner by more than 5%. The plugin switches immediately if the winner becomes ineligible or a higher priority takes precedence. On a first pick, equal scores favor the earlier reset, then the account pseudonym. The host controls which candidates are offered.

## Passive startup

The plugin learns from ordinary requests through `usage.handle`. A known weekly window keeps ranking on its last sample until its reset, because only a request through that account can refresh the sample. When no account has a known weekly window, the host can choose an account without current data. While another subscription ranks, an account without a known weekly window, as after a restart or its weekly reset, gets one real request per `stale_seconds` so that it reports its quota. The plugin excludes disabled and operator-excluded accounts, temporary blocks and accounts at or below reserve. The host offers only accounts it can use and keeps the status `error` on an account until a request through it succeeds, so that status does not exclude an account. A known depleted window remains binding until its reset, even if its sample ages. If all candidates are blocked the plugin returns HTTP 503. After a reset the host can supply the next real observation. The plugin never sends probes, redeems credits, requests extra usage or reads credential files.

Codex can report its entire week in the primary window. A 10,080-minute window is enough to rank an account. A reported 300-minute window also constrains selection. With an active limit such as `premium`, an observation belongs to that account and limit. Models share it only when usage reports associate them with the same limit. Claude uses unified weekly and optional five-hour headers when available. The [protocol notes](docs/protocol.md) cover the upstream contract and limitations.

## Native configuration

Registration exposes fields through the host's native plugin configuration menu. The following example fits under `plugins.configs.<pluginID>`.

```yaml
label_key: "choose-a-stable-local-namespace-before-first-use"
enabled: true
priority: 1
excluded: []
account_priorities: {}
reserve: 0
affinity: false
stale_seconds: 900
```

Use dashboard pseudonyms in `excluded` and as keys in `account_priorities`. The host owns the scalar `priority` and `enabled` fields. The plugin uses `account_priorities` for individual accounts. Higher manual account priority overrides hourly scores among host-eligible candidates. `stale_seconds` marks a sample as old on the dashboard, drops usage reports that arrive later than that, sets how long a 401, 403 or 429 blocks an account and spaces discovery requests to an account without a known weekly window. An old sample still ranks. Reserve is a remaining fraction in each window, from zero to less than one. An account at the reserve is unavailable. Optional affinity reuses an eligible account within the same caller, provider, model and session at the winning priority. Requests without a session identity follow the normal ranking. Retain `label_key` across restarts so operator rules retain their targets. Use a separate namespace value for pseudonyms. Invalid configuration retains the previous policy.

## Dashboard

The host menu opens the static page under the actual `/v0/resource/plugins/<pluginID>/dashboard` resource. It contains no account data. Enter the existing management key to fetch `/v0/management/quota-pilot/state` on the same origin. The key stays in the password field in memory and is never saved to browser storage or put in URLs. Use the host's normal access protections and HTTPS for remote use.

Cards show pseudonyms, provider, freshness, weekly/5h remaining and resets, manual policy, and current decisions. Solid graphs show observed weekly remaining; dashed graphs show a linear projection to reset. The 1/3/6/24h rates use observations within each horizon and reset epoch, with at least three minutes between endpoints. Values are percentage points per hour. A three-hour-horizon rate estimates runout and unused percentage at reset. Sparse, stale, increasing, or missing data leaves projections unknown. Predictions do not influence selection. History stays in memory until restart.

## Build and synthetic verification

Use macOS arm64 with Go 1.23 or newer and Xcode command line tools. Run the [synthetic checks](docs/verification.md) on a macOS arm64 prod-code node.

```sh
prod-code exec -- sh scripts/verify.sh
```

The script checks the platform, resolves the pinned YAML dependency, formats and vets the completed source, runs this plugin's focused tests with the race detector, builds a genuine c-shared dylib, and compiles a C dlopen caller against the generated header. The caller exercises init, configuration, passive usage, selection/rejection, management/resources, error envelopes, free, and shutdown. No running proxy or account is involved. Ignored build output is not a release artifact.

To build the library locally on the same platform, run the following commands.

```sh
mkdir -p build
CGO_ENABLED=1 go build -buildmode=c-shared -o build/quota-pilot.dylib .
```

## Install and rollback

No live installation is performed. Preserve the current host configuration and any existing plugin binary. Copy the verified arm64 library as `quota-pilot.dylib` into the directory named by `plugins.dir`. The host uses the filename to discover the plugin under the ID `quota-pilot`. Set global `plugins.enabled: true`, then put the native configuration above under `plugins.configs.quota-pilot`. Configure through the host menu, confirm the dashboard resource appears, and review the passive startup behavior before enabling scheduling. Apply restarts under the host's normal operational procedure. Do not unload an actively used Go shared library in place.

To roll back, disable/remove the plugin through host management, restore the saved configuration and previous binary if replacing one, then use the normal controlled host restart procedure. The plugin never modifies provider data or credential storage.

No license grant has been declared. Licensing is reserved for the owner to decide.
