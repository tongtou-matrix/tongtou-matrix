# `internal/adapter`

`SeatAdapter` defines provider capabilities, dispatch, receipt polling, and interruption. `Dispatcher` applies task, risk, quota, cost, network grant, and external action checks before invoking a provider.

The package imports only the Go standard library, `pkg/protocol`, `internal/provenance`, `internal/redact` and `golang.org/x/sys`. The Ollama adapter reads the loaded window from loopback `/api/ps`. Physical RAM below 24 GiB is only a diagnostic clue when the window is missing. `DispatchStore` is a narrow interface for application storage. `MemoryDispatchStore` supports isolated tests and in-process use; it does not survive process restart. Applications requiring restart durability must supply an implementation with equivalent atomic transitions, including task state and bound Grant rechecks when marking an action dispatched.

Construct a dispatcher with `NewDispatcher(store)`, bind seats with frozen `CapManifest` values, and register tasks before dispatch. Wire `R1WriteGate`, `UsageBillingGate`, `CostBoundVerifier`, `OwnerACKVerifier`, and `OnLeadHalt` according to the application's policy. Network dispatch requires an active `EgressGrant`.

Run `go test -race -count=1 ./internal/adapter` from the repository root.

## Persistent CLI seats

The workbench defaults to one process per call. Set `TONGTOU_CODEX_TRANSPORT=persistent` or `TONGTOU_CLAUDE_TRANSPORT=persistent` in the host environment before startup to enable each route independently. Codex uses `app-server --listen stdio://`. Claude uses bidirectional `stream-json` with background tasks disabled. Grok keeps its one-shot streaming output. ACP requires an explicitly supplied codec. Calls with per-turn peer credentials, MCP bindings or delegated write leases stay one-shot.

Each signed-in session, thread and role owns its process tree. A configuration, permission, worktree identity or session generation change retires the old connection before reuse. Idle seats send no probes or model requests. After five minutes without work or a pending approval, the host shuts down the tree and requires confirmed exit before reporting `dormant`. The next explicit command starts fresh. Durable local records survive, and provider IDs never trigger automatic resume on this transport. An unexpected approval request, broken pipe or incomplete turn fails closed without replay.
