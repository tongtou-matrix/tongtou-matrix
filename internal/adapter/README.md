# `internal/adapter`

`SeatAdapter` defines provider capabilities, dispatch, receipt polling, and interruption. `Dispatcher` applies task, risk, quota, cost, network grant, and external action checks before invoking a provider.

The package imports only the Go standard library, `pkg/protocol`, `internal/provenance`, and `internal/redact`. `DispatchStore` is a narrow interface for application storage. `MemoryDispatchStore` supports isolated tests and in-process use; it does not survive process restart. Applications requiring restart durability must supply an implementation with equivalent atomic transitions, including task state and bound Grant rechecks when marking an action dispatched.

Construct a dispatcher with `NewDispatcher(store)`, bind seats with frozen `CapManifest` values, and register tasks before dispatch. Wire `R1WriteGate`, `UsageBillingGate`, `CostBoundVerifier`, `OwnerACKVerifier`, and `OnLeadHalt` according to the application's policy. Network dispatch requires an active `EgressGrant`.

Run `go test -race -count=1 ./internal/adapter` from the repository root.
