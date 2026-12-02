# Testing

## Running the tests

```bash
# Unit tests, as CI runs them
go test -race -count=1 ./...

# End-to-end tests against OpenWrt booted in a container (needs docker)
./hack/e2e.sh                          # OpenWrt 25.12.6, the supported release
OPENWRT_VERSION=<version> ./hack/e2e.sh # another release, for a one-off check

# Lint with the version CI pins, including the e2e package
GOTOOLCHAIN=go1.27.4 go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --build-tags=e2e ./...
```

## Contracts

The webhook makes promises to parties that never see its code: external-dns, rpcd on the router, the sections on the router it does not own, the operators who configure it, and the dashboards built on its metrics. Each promise is a contract. A contract is stated once, in a comment next to the code that implements it, and pinned by a test that fails when the code stops keeping it.

| Contract | Declared in | Pinned by |
| --- | --- | --- |
| Webhook wire protocol with external-dns: media type, paths, status codes, JSON bodies | the constant block in `internal/webhookserver/server.go` | `TestExternalDNSContract_*` in `internal/webhookserver/contract_test.go`, which call the webhook through the client external-dns runs, and `TestGolden_*` in `golden_test.go`, which pin the bytes of each response and decode request bodies captured from the external-dns v0.24.0 client |
| rpcd: the uci calls the provider makes and the statuses it relies on | the constant block in `internal/provider/provider.go` | `TestRPCDContract_ACLGrantsExactlyTheCallsMade` in `internal/provider/acl_test.go`; the statuses against a real rpcd in `e2e/e2e_test.go`, `TestReadsSurviveInvalidUTF8OnTheRouter` there for rpcd returning option values byte for byte, and `TestBatchesLeaveForeignPendingChangesAlone` there for apply and revert leaving other sessions' and root's pending changes alone |
| A batch stays in one rpcd session and commits all or nothing | `ApplyChanges` in `internal/provider/provider.go` and `Session` in `internal/ubus/client.go` | `TestApplyChanges_SessionLostMidBatchFailsWithNothingCommitted`, `TestApplyChanges_NoDataAfterStagingIsAnError`, `TestApplyChanges_NothingToDo` and `TestApplyChanges_NothingLeftToStageSkipsApply` in `internal/provider/provider_test.go`, `TestSession_IsFreshAndNeverLogsInAgain` in `internal/ubus/client_test.go`; `TestFailedBatchLeavesNothingStaged` reads rpcd's session directories in the e2e test, and `TestStagedDeltasSeesSessionChanges` checks that a staged change shows up there |
| Names and CNAME targets are host names, so nothing reaches dnsmasq as a directive | `isHostname` in `internal/provider/provider.go` | `internal/provider/hostname_test.go`; `TestInjectedNamesNeverReachTheRouter` in the e2e test |
| A sync converges: what the provider writes reads back as the same record, and the second sync plans nothing | `AdjustEndpoints` and `supported` in `internal/provider/provider.go` | `TestSyncConverges` and `TestWrittenRecordsReadBack` in `internal/provider/convergence_test.go`, which run the external-dns planner |
| dnsmasq keeps starting: no CNAME loop and no repeated alias among all `cname` sections | the comment at the top of `internal/provider/cname.go` | `TestApplyChanges_LeavesOutCNAMEsDnsmasqRejects` and `TestApplyChanges_RefusedUpdateKeepsTheOldRecord` in `internal/provider/cname_test.go`, `TestScenario_*` in `scenario_test.go` and `TestProperty_SyncKeepsDnsmasqStartingAndConverges` in `property_test.go`, which run the external-dns planner; `TestDnsmasqSurvivesRefusedCNAMEs` in the e2e test restarts dnsmasq after each attempt |
| One refused record never blocks the others: it is left out, logged and counted, and the rest is committed | the `ApplyChanges` comment in `internal/provider/provider.go` | `TestApplyChanges_RefusedRecordsDoNotBlockTheBatch` and `TestSync_RefusedCNAMEDoesNotBlockOtherRecords` in `internal/provider/poison_test.go`, which runs the external-dns planner with the sync, upsert-only and create-only policies |
| A transaction never commits an unsafe prefix of a safe final graph | `stageAndApply` in `internal/provider/provider.go` | `TestTransaction_NeverCommitsAnUnsafePrefix` and `TestTransaction_CancellationBeforeSecondUpdateCommitsNothing` use fake time to stall the batch for six seconds between the two updates; `TestTransaction_ClientWaitsForTheEntireSlowBatch` uses the real external-dns client and a 16-second HTTP response |
| Single configured dnsmasq instance; multi-instance configs rejected without writes | `read` in `internal/provider/provider.go` | `TestTopology_*` pins the preflight and mutation-session checks, ownership independence and zero-instance meaning; `TestMultipleDNSMasqInstancesAreRejected` exercises the real router |
| Ownership: which sections the provider reads and deletes | `ownerOption` in `internal/provider/provider.go` | `TestOwnershipContract` and `TestCreatedSectionsAreOwned` in `internal/provider/ownership_test.go`; the e2e test checks that unmarked sections survive |
| Configuration: environment variable names and defaults | `environment()` in `internal/config/config.go` | `TestLoad_EnvironmentContract*` and `TestLoad_IgnoresVariablesOutsideTheContract` in `internal/config/config_test.go` |
| Metric names and labels | the metric block in `internal/dnsmetrics/metrics.go` | `TestRegister_MetricContract` in `internal/dnsmetrics/metrics_test.go` |

Where the documentation repeats a contract for operators, a drift test compares the copy with the source: `TestEnvironmentReferenceMatchesContract` checks the environment variable reference, `TestMonitoringGuideMatchesContract` the metrics table, and `TestDocumentedACLsMatchTheFile` every quoted copy of `hack/rpcd-acl.json`.

### Changing a contract

1. Change the test's expectation first and watch it fail.
2. Change the code, then the documentation the drift tests point at.
3. Say in the commit message who is affected: a renamed variable or metric breaks existing deployments and dashboards.

A new contract test counts only after it has failed once: break the code it pins, watch the test go red, and restore the code.

## Fakes

Tests fake the router and the provider at the wire level, never with per-method mocks. `internal/ubus` tests run against an `httptest` emulation of the ubus endpoint. `internal/provider` tests run against an in-memory emulation of the rpcd `uci` object that stages changes per session the way rpcd does. A fake that accepts a call the real service rejects hides a broken contract, so the fakes reject anything outside it: the `uci` fake refuses any config but `dhcp` and an `apply` without `rollback: false`.

## End-to-end tests

`hack/e2e.sh` boots the official OpenWrt rootfs image in a container, installs `hack/rpcd-acl.json`, and runs `e2e/e2e_test.go` (build tag `e2e`) against it. The test resolves the records through the router's own dnsmasq. A behaviour the design relies on, such as dnsmasq not restarting on address changes, the ACL confining the login to `dhcp`, or sections without the marker surviving, gets an assertion there.

## Time

Tests that wait for a timeout or a cache to expire run on the fake clock of `testing/synctest`, so they take no wall-clock time and cannot flake on a slow machine; see `internal/healthserver/readiness_test.go`. The e2e tests run against a real router and stay on real time.
