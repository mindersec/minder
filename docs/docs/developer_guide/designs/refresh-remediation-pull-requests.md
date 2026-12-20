# Refreshing an open remediation pull request

Proposal for [Minder #2880](https://github.com/mindersec/minder/issues/2880)

## Background

When a change to `main` leaves a Minder PR with a merge conflict, the maintainer
has to resolve it by hand. Even if the rule still fails, `shouldRemediate`
returns `do_nothing` while the PR is pending.

Starting over splits the review across two PRs. If a maintainer closed the first
PR because they wanted to handle the fix themselves, opening another one would
ignore that decision.

**Related work.** [Dependabot] stops rebasing by default once someone adds a
commit. [Renovate] also leaves those branches alone and can regenerate a
conflicting update on the new base.

## Goals and non-goals

Minder should resolve conflicts on the existing PR branch so maintainers can
pick up the review where they left off without asking for a rebase. A
contributor who pushes to that branch takes over the PR.

If a PR still merges cleanly, leave it alone to avoid restarting CI every time
someone pushes to `main`. Comment commands and per-rule settings can wait.

## Overview

When GitHub reports a conflict, Minder can rerun the fix on the latest base as
long as the PR branch still points to the commit Minder pushed.

### Case A. A maintainer edits the base branch

Suppose `autogen-insights` proposes a new homepage, enables `reports-accepted`
and adds a reporting policy. While the PR is open, a maintainer merges a change
into `main` that enables reporting and adds a contact for vulnerability reports.
GitHub reports a conflict.

```mermaid
flowchart LR
    A[Original main] --> B[Main with contact]
    A --> C[Original fix]
    B --> D[Regenerated fix]
    C -. Same PR .-> D
```

Rerunning the YAML edit on B keeps the contact and the reporting flag. Only the
homepage and policy change in D.

```diff
 project:
-  homepage: https://github.com/example/foo
+  homepage: https://foo-project.dev/
   vulnerability-reporting:
     reports-accepted: true
     contact:
       name: Vulnerability List
       primary: true
       email: vulns@example.com
+    policy: https://github.com/example/foo/blob/main/SECURITY.md
```

### Case B. A contributor edits the PR branch

```mermaid
flowchart LR
    A[Original main] --> B[New main]
    A --> C[Minder fix] --> D[Contributor commit]
```

Regenerating the fix would discard commit D, so Minder stops tracking the PR and
leaves it open even if the rule passes. If the contributor closes it while the
rule still fails, Minder won't open a replacement.

Once the rule passes or an evaluation error turns remediation off, a later
failure can trigger a new PR. The contributor's branch must stay intact.

## When to refresh

When Minder opens a PR, it should record the PR number, target repository and
branch, head branch and the SHA it pushed. Minder owns the PR while those values
match. [Older PRs](#older-prs) need a one-time check first.

[Fetch the PR by number][get-pr] if the rule still fails while the fix is
pending. Check ownership again immediately before closing a PR. GitHub closes
PRs by number, so a contributor could still push between that check and the
close.

| First matching condition                                | Action                                                                      | Return                              |
| ------------------------------------------------------- | --------------------------------------------------------------------------- | ----------------------------------- |
| Rule passes or evaluation returns an error (`turn_off`) | Close only an open PR Minder owns. Otherwise stop tracking it.              | `ErrActionSkipped` on success       |
| PR already closed                                       | Stop tracking it.                                                           | `ErrActionFailed`                   |
| Target, head branch or head SHA missing or changed      | Leave the PR open and stop tracking it.                                     | `ErrActionFailed`                   |
| `mergeable` is `true`                                   | Keep the current fix.                                                       | `ErrActionPending`                  |
| `mergeable` is `null`                                   | Retry for up to 10 seconds. If still unknown, wait for the next evaluation. | `ErrActionPending` if still unknown |
| `mergeable` is `false`                                  | Rerun the edits on the latest base.                                         | `ErrActionPending` after the push   |

If Minder returned `ErrActionSkipped` for a closed PR while the rule still
failed, the next evaluation would start another PR for the same failure.
`ErrActionFailed` prevents that.

### Replacing the fix

Use the same edits as a fresh PR. In case A, a `minder.content` template could
drop the contact because it replaces the whole file. A `minder.delete` pattern
could also match a file that wasn't there when Minder opened the PR. Reviewers
would see those changes in the diff.

Keep a single Minder commit on the PR by replacing the old commit with a
compare-and-swap push against the recorded SHA. If there's nothing to commit or
the branch moved, return `ErrActionFailed` and leave the branch alone.

Save the new SHA after the push. If that write fails, the old SHA won't match on
the next evaluation and Minder will stop tracking the PR.

## Older PRs

Older records have only a PR number. If the repository and both branches match
and the PR has a single commit, compare the author's email with
`GitHub.GetPrimaryEmail()`. Save the SHA only if both addresses are nonempty and
match. Otherwise leave the PR to the maintainer.

Anyone can set a commit's author email, so never use this check to override a
recorded SHA.

## Example PR comments

Post one [status comment][comments] when the first refresh starts. Even if the
PR needs four refreshes, edit the same comment so reviewers can see the latest
result without a new comment notification for each attempt.

> This PR conflicts with `main`. I'm applying the fix again on `7a69fa0`.

After a successful push, include the new SHA.

> Replaced the fix with `94f0da1` on top of `7a69fa0`.

If a contributor pushes first, explain why Minder stopped.

> The branch moved from `182fc4b` to `45ac612`. I stopped the update and left
> your commit in place.

[Dependabot]:
  https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/manage-your-dependency-security/manage-dependabot-prs
[Renovate]: https://docs.renovatebot.com/updating-rebasing/
[get-pr]: https://docs.github.com/en/rest/pulls/pulls#get-a-pull-request
[comments]:
  https://github.com/mindersec/minder/blob/96268153322e835c6d1a072b4b9fd8bf95043e66/internal/engine/eval/vulncheck/review.go#L353-L376
