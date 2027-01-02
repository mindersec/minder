# Classifying and handling upstream cleanup failures

Proposal for [Minder #7559](https://github.com/mindersec/minder/issues/7559)

## Background

Minder cleans up external provider state in several places: closing
remediation pull requests, issues, and security advisories when a rule passes
(resources created and tracked by Minder), deregistering webhooks when a
repository or entity is deleted (triggered by a user in Minder or an upstream
deletion), and cleaning up entities and installations when a provider or
project is removed.

Today, these paths handle external failures inconsistently:

- **Remediation and alert close paths** ([`pull_request`][pr-off],
  [`issue`][issue-off], [`security_advisory`][advisory-off]) keep the external
  ID and retry up to `MaxCloseAttempts` (5) via `mindergh.ShouldRetry`,
  dropping the ID on permanent errors or after the cap. `issue` and
  `security_advisory` treat `404`/`410` as already closed (`ErrActionSkipped` /
  `ErrActionTurnedOff`), while `pull_request` counts `404`/`410` as
  `ErrActionFailed` and drops the ID immediately.
- **Entity and repository deletion** ([`DeregisterAndDeleteEntity`][dereg-del]
  from `#7473`, [`deleteRepository`][repo-del] from `#7583`) logs provider
  instantiation or `DeregisterEntity` failures and deletes the database row so
  orphaned entities can always be removed.
- **Provider deletion** differs between providers: [GitLab's `Delete`][gl-del]
  logs a warning and returns `nil` when `Build` fails and stops looping on
  `IsAuthorizationError`, whereas [GitHub's `Delete`][gh-del] still returns an
  error if `GetCredentialStateForProvider` or `Build` fails, blocking database
  removal in `providerManager.deleteByRecord`.

Without a shared convention, retries burn API quota and delay local cleanup on
errors that cannot succeed, while transient errors can be dropped prematurely
or retried inconsistently across providers.

## Goals and non-goals

### Goals

- Classify upstream cleanup failures into **transient** (bounded retry) and
  **permanent or unrecoverable** (log and proceed) across Minder.
- Keep deletion non-blocking on permanent upstream failures or permanently
  invalid credentials so Minder never traps orphaned rows, while returning
  retryable errors on transient failures (including transient DB/credential
  load errors) during user-initiated deletes.
- Define a lightweight error-classification contract using Go error interfaces
  and `errors.Is` / `errors.AsType` rather than introducing a new subsystem.

### Non-goals

- Building a new asynchronous retry queue, job scheduler, or saga engine.
- Changing how `handleUpstreamGone` handles registry `ErrEntityGone` on
  artifacts (`internal/entities/handlers/handler.go`), which intentionally
  deletes on the first `ErrEntityGone`.
- Modifying evaluation or ingestion retry behavior outside cleanup paths.

## Upstream cleanup failure cases

Cleanup failures fall into four concrete cases:

| Case | Example | Bucket | Expected behavior |
| :--- | :--- | :--- | :--- |
| 1. Temporary server or network failure | HTTP `5xx`, rate limit, timeout, `ECONNRESET` | Transient | Bounded retry where state is tracked; return retryable error on user-initiated delete |
| 2. Access permissions revoked | GitHub App uninstalled, token revoked, repo removed | Permanent | Log, short-circuit remaining entities for that provider, proceed with local delete |
| 3. Entity deleted upstream | Repo, PR, issue, or tag deleted on GitHub or GitLab | Permanent | Log and proceed; drop external ID or delete DB row |
| 4. Minder lost track of upstream state | User deletes stale/orphaned entity or provider in Minder | Permanent / Unrecoverable | Never block local DB cleanup; log context and complete deletion |

For permanent or unrecoverable cases (2, 3, and 4), retrying burns API quota
and delays cleanup without changing the outcome.

## Design overview

![Cleanup failure flow](./images/upstream-cleanup-failure-flow.png)

### 1. Shared error classification contract

Rather than exporting plain boolean helpers, extend the classification pattern
in [`internal/providers/github/common.go`][gh-transient] into Go error
interfaces and sentinel errors in `pkg/providers/v1` matched via `errors.Is`
and `errors.AsType`:

- **Transient (`TransientError` interface):** Matched first via
  `errors.AsType[providers.TransientError](err)` because GitHub returns HTTP
  `403` for both primary/secondary rate limits (`RateLimitError` /
  `AbuseRateLimitError`) and permission errors. Providers wrap `429`, rate
  limits, HTTP `5xx` (`ErrServerError`), `context.DeadlineExceeded`, network
  timeouts, `syscall.ECONNRESET`, `syscall.ECONNREFUSED`, and transient
  database or credential-load failures into a `TransientError` (requiring
  `RetryAfter() *time.Time`, returning `nil` when no wait time is known, so
  `errors.AsType[providers.TransientError]` cannot match plain `error`s or
  `404`s). Downstream retry helpers can accept `providers.TransientError`
  directly instead of an untyped `error`:

  ```go
  type TransientError interface {
      error
      RetryAfter() *time.Time
  }
  ```
- **Gone (`ErrEntityGone` sentinel):** Matched via `errors.Is` for HTTP `404`,
  `410`, or provider not-found errors. Treated as already cleaned up upstream.
- **Authorization failure (`ErrAuthorization` / `AuthorizationError`):**
  Matched via `errors.Is` / `errors.AsType` only for HTTP `401` or `403` errors
  that are **not** rate-limit errors (providers classify `TransientError`
  first).
- **Unrecoverable / Permanent (default):** All other `4xx` errors (validation
  errors), missing properties, or missing, invalid, or undecryptable provider
  credentials.

Defaulting unknown errors to non-retryable prevents unbounded retry loops on
unexpected client errors, while classifying `TransientError` first prevents a
rate-limited `403` from short-circuiting provider deletion.

### 2. Rules by cleanup context

1. **Deletion paths (entity, repository, provider, project):**
   Split deletion behavior by error bucket. When `errors.Is(err,
   ErrEntityGone)`, access is permanently lost, or provider credentials are
   missing, invalid, or undecryptable, log `provider_id`, `entity_id`, and
   `err` and proceed with the local DB delete (short-circuiting remaining
   entities in `githubProviderManager.Delete` on `AuthorizationError` just as
   GitLab's `Delete` already does). When `errors.AsType[TransientError](err)`
   matches on a user-initiated delete (including a transient DB or
   credential-load error while building the provider), return a retryable error
   instead of deleting the DB row so live webhooks are not orphaned without
   Minder tracking them.
2. **Tracked remediation and alert close paths:**
   When turning a rule `off`, retain the external ID (`PR`, `issue`, or
   `advisory` metadata) and return an error only when
   `errors.AsType[TransientError](err)` matches and
   `CloseAttempts < MaxCloseAttempts` (5), optionally honoring `RetryAfter()`.
   On `404`/`410`, clear the ID and return `ErrActionSkipped` for `pull_request`
   and `issue` remediations (rather than `ErrActionTurnedOff`) so the rule is
   not marked failed, since on GitHub a `404` can mean lost access to a
   private repo rather than confirmed closure; `security_advisory` alerts keep
   returning `ErrActionTurnedOff` so Minder does not repeatedly try to close
   them on subsequent evaluations.
   On any other permanent error or when `CloseAttempts >= MaxCloseAttempts`,
   clear the ID and return `ErrActionFailed`.
3. **Reconciler deletion handlers (`internal/reconcilers/entity_delete.go`):**
   `deleteRepository` and `deleteArtifact` treat missing entities
   (`ErrEntityNotFound` / `codes.NotFound`) as no-ops (`return nil`) and rely on
   `DeregisterAndDeleteEntity` / `deleteRepository` to handle provider
   instantiation or deregistration failures without failing the reconciler
   event.

## Existing paths and incremental rollout

Each follow-up change stays small and independent:

1. **Typed error contracts in `pkg/providers/v1`:** Introduce `TransientError`
   (requiring `RetryAfter() *time.Time`, returning `nil` when unknown) and
   `AuthorizationError` / `ErrAuthorization` alongside `ErrEntityGone`, wrap
   provider errors from `internal/providers/github/common.go` and
   `internal/providers/gitlab` (classifying transient errors before `403`
   auth), migrate `ShouldRetry` and the PR list check in `pull_request.go:416`
   to `TransientError`, remove `IsTransientError` so only one classifier
   remains, and add unit tests verifying that a plain `error` and a `404` do
   not match `TransientError`.
2. **Align `pull_request.runOff` on `404`/`410`:** Drop the PR ID and return
   `ErrActionSkipped` (rather than `ErrActionFailed` or
   `ErrActionTurnedOff`), since on GitHub a `404` can mean lost private-repo
   access rather than confirmed closure.
3. **Propagate transient errors on user-initiated deletes:** Add a delete
   mode/option to `DeregisterAndDeleteEntity` (and `DeleteByID` /
   `DeleteEntityByID`) so controlplane callers propagate `TransientError` as
   a retryable error (instead of deleting the DB row), while
   `internal/reconcilers/entity_delete.go` keeps log-and-delete for upstream
   deletes; update GitLab's `Delete` and GitHub's `Delete` the same way for
   user-initiated deletes.
4. **Harden `githubProviderManager.Delete`:** Proceed with local deletion
   only when credentials are missing, invalid, or undecryptable (instead of
   on all `GetCredentialStateForProvider` / `Build` errors), and stop the
   entity loop on `AuthorizationError` before calling `DeleteInstallation`.

[pr-off]:
  https://github.com/mindersec/minder/blob/ce59de15840f60bd3d2c7545df39db5e5801f816/internal/engine/actions/remediate/pull_request/pull_request.go#L486-L515
[issue-off]:
  https://github.com/mindersec/minder/blob/ce59de15840f60bd3d2c7545df39db5e5801f816/internal/engine/actions/remediate/issue/issue.go#L376-L423
[advisory-off]:
  https://github.com/mindersec/minder/blob/ce59de15840f60bd3d2c7545df39db5e5801f816/internal/engine/actions/alert/security_advisory/security_advisory.go#L241-L269
[dereg-del]:
  https://github.com/mindersec/minder/blob/ce59de15840f60bd3d2c7545df39db5e5801f816/internal/entities/service/service.go#L276-L305
[repo-del]:
  https://github.com/mindersec/minder/blob/ce59de15840f60bd3d2c7545df39db5e5801f816/internal/repositories/service.go#L427-L444
[gl-del]:
  https://github.com/mindersec/minder/blob/ce59de15840f60bd3d2c7545df39db5e5801f816/internal/providers/gitlab/manager/manager.go#L143-L206
[gh-del]:
  https://github.com/mindersec/minder/blob/ce59de15840f60bd3d2c7545df39db5e5801f816/internal/providers/github/manager/manager.go#L169-L209
[gh-transient]:
  https://github.com/mindersec/minder/blob/5a9f0205e22feae95b24d5b64b051527fd35e26d/internal/providers/github/common.go#L1244-L1283
