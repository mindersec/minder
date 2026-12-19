# Classifying and handling upstream cleanup failures

Proposal for [Minder #7559](https://github.com/mindersec/minder/issues/7559)

## Background

Minder cleans up external provider state in several places: closing
remediation pull requests, issues, and security advisories when a rule passes,
deregistering webhooks when a repository or entity is deleted, and cleaning up
entities and installations when a provider or project is removed.

Today, these paths handle external failures inconsistently:

- **Remediation and alert close paths** ([`pull_request`][pr-off],
  [`issue`][issue-off], [`security_advisory`][advisory-off]) keep the external
  ID and retry up to `MaxCloseAttempts` (5) when `mindergh.IsTransientError`
  matches, dropping the ID on permanent errors or after the cap. `issue` and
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
- Keep user-initiated or local-state deletion non-blocking so Minder never traps
  orphaned database rows behind broken upstream state.
- Define a lightweight error-classification contract that reuses existing
  helpers (`IsTransientError`) rather than introducing a new subsystem.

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
| 1. Entity deleted upstream | Repo, PR, issue, or tag deleted on GitHub or GitLab | Permanent | Log and proceed; drop external ID or delete DB row |
| 2. Access permissions revoked | GitHub App uninstalled, token revoked, repo removed | Permanent | Log, short-circuit remaining entities for that provider, proceed with local delete |
| 3. Temporary server or network failure | HTTP `5xx`, rate limit, timeout, `ECONNRESET` | Transient | Bounded retry where state is tracked; otherwise log and proceed |
| 4. Minder lost track of upstream state | User deletes stale/orphaned entity or provider in Minder | Permanent / Unrecoverable | Never block local DB cleanup; log context and complete deletion |

For permanent or unrecoverable cases (1, 2, and 4), retrying burns API quota
and delays cleanup without changing the outcome.

## Design overview

![Cleanup failure flow](./images/upstream-cleanup-failure-flow.png)

### 1. Shared error classification contract

Extend the classification pattern in
[`internal/providers/github/transient.go`][gh-transient] into a small,
provider-agnostic helper (for example in `pkg/providers/v1` or
`internal/providers/errors`) with two predicates and a default:

- **Transient (`IsTransientError`):** Rate limits (`429`, GitHub
  `RateLimitError` / `AbuseRateLimitError`), HTTP `5xx` (`ErrServerError`),
  `context.DeadlineExceeded`, network timeouts, `syscall.ECONNRESET`, and
  `syscall.ECONNREFUSED`.
- **Gone (`IsNotFound` / `ErrEntityGone`):** HTTP `404`, `410`, or provider
  not-found sentinel errors. Treated as already cleaned up upstream.
- **Unrecoverable / Permanent (default):** All other `4xx` errors (`401`,
  `403`, validation errors), missing properties, or uninstantiable providers.

Defaulting unknown errors to non-retryable prevents unbounded retry loops on
unexpected client errors.

### 2. Rules by cleanup context

1. **Deletion paths (entity, repository, provider, project):**
   Local deletion must always succeed even when upstream cleanup cannot run.
   Log `provider_id`, `entity_id`, and `err`, skip upstream deregistration on
   uninstantiable providers, and proceed with the DB delete. When iterating
   entities in `githubProviderManager.Delete`, break early on authorization
   failures (`401`/`403`) just as GitLab's `Delete` already does.
2. **Tracked remediation and alert close paths:**
   When turning a rule `off`, retain the external ID (`PR`, `issue`, or
   `advisory` metadata) and return an error only when `IsTransientError(err)` is
   true and `CloseAttempts < MaxCloseAttempts` (5). On `404`/`410`, return
   `ErrActionSkipped` / `ErrActionTurnedOff` and clear the ID so the rule is
   not marked failed for an already-deleted upstream object. On any other
   permanent error or when `CloseAttempts >= MaxCloseAttempts`, clear the ID
   and return `ErrActionFailed`.
3. **Reconciler deletion handlers (`internal/reconcilers/entity_delete.go`):**
   `deleteRepository` and `deleteArtifact` treat missing entities
   (`ErrEntityNotFound` / `codes.NotFound`) as no-ops (`return nil`) and rely on
   `DeregisterAndDeleteEntity` / `deleteRepository` to handle provider
   instantiation or deregistration failures without failing the reconciler
   event.

## Existing paths and incremental rollout

Each follow-up change stays small and independent:

1. **Shared classification helper:** Extract `IsTransientError` and a shared
   `IsNotFound` / `IsAuthorizationError` check from
   `internal/providers/github/transient.go` and `internal/providers/gitlab` so
   providers and actions use one definition.
2. **Align `pull_request.runOff` on `404`/`410`:** Match `issue.go` and
   `security_advisory.go` by treating `404`/`410` on `ClosePullRequest` as
   already closed (`ErrActionSkipped`) instead of `ErrActionFailed`.
3. **Harden `githubProviderManager.Delete`:** Match GitLab's `Delete` (`#7189`)
   by logging and proceeding when `GetCredentialStateForProvider` or `Build`
   fails, and stopping the entity loop on authorization failures before calling
   `DeleteInstallation`.

[pr-off]:
  https://github.com/mindersec/minder/blob/main/internal/engine/actions/remediate/pull_request/pull_request.go#L486-L515
[issue-off]:
  https://github.com/mindersec/minder/blob/main/internal/engine/actions/remediate/issue/issue.go#L376-L423
[advisory-off]:
  https://github.com/mindersec/minder/blob/main/internal/engine/actions/alert/security_advisory/security_advisory.go#L241-L269
[dereg-del]:
  https://github.com/mindersec/minder/blob/main/internal/entities/service/service.go#L276-L305
[repo-del]:
  https://github.com/mindersec/minder/blob/main/internal/repositories/service.go#L427-L444
[gl-del]:
  https://github.com/mindersec/minder/blob/main/internal/providers/gitlab/manager/manager.go#L143-L206
[gh-del]:
  https://github.com/mindersec/minder/blob/main/internal/providers/github/manager/manager.go#L169-L209
[gh-transient]:
  https://github.com/mindersec/minder/blob/main/internal/providers/github/transient.go#L18-L61
