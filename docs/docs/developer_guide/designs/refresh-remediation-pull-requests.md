# Refreshing an open remediation pull request

Proposal for [Minder #2880](https://github.com/mindersec/minder/issues/2880)

## Background

Minder opens a PR to fix a failing rule. A maintainer merges a conflicting
change into `main`. The rule still fails, but the remediation is pending, so
`shouldRemediate` returns `do_nothing`. The maintainer now has to resolve a
conflict in a fix Minder could generate again.

## Goals and non-goals

Keep the review on the same PR. Preserve changes merged into `main`. If someone
pushes to the PR branch, let them finish the work.

A PR that merges cleanly can stay behind `main`. Updating it after every push
would restart CI for unrelated changes. Leave comment commands and per-rule
settings for later.

## Overview

Refresh a PR only when it conflicts and Minder still owns the branch.
[Dependabot] stops rebasing by default once someone adds a commit. [Renovate]
also leaves those branches alone and can regenerate a conflicting update on the
new base. That approach lets Minder keep edits already merged.

### Case A. A maintainer edits the base branch

Suppose `autogen-insights` proposes a new homepage, enables `reports-accepted`
and adds a reporting policy. A maintainer merges a change that enables reporting
and adds a contact. GitHub reports a conflict.

```mermaid
flowchart LR
    A[Original main] --> B[Main with contact]
    A --> C[Original fix]
    B --> D[Regenerated fix]
    C -. Same PR .-> D
```

Apply the two remaining edits to the maintainer's version. A targeted YAML edit
keeps the contact and the reporting flag. Replacing the file with the original
template would lose the contact.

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

Regenerating from `main` would discard the contributor's commit. Leave the
branch untouched and the PR open, even if the rule later passes.

## When to refresh

When opening a PR, save its number, target repository and branch, head branch
and the SHA Minder pushed. The branch tells Minder where to push. The SHA
identifies the commit it owns.

When the rule still fails and its `pull_request` remediation is pending, [fetch
the PR by number][get-pr] before returning `do_nothing`. If the lookup fails,
return the error with the stored metadata. The next attempt must check that PR
again before considering a new one.

Compare the live target, head branch and SHA with the record before refreshing
and immediately before closing. GitHub closes a PR by number, so a push can
still land between the last check and the close.

| First matching condition                                | Action                              | Return                            |
| ------------------------------------------------------- | ----------------------------------- | --------------------------------- |
| PR already closed                                       | Leave it closed.                    | `ErrActionSkipped`                |
| Target or head missing or changed                       | Leave the PR alone and report why.  | `ErrActionFailed`                 |
| Rule passes or evaluation returns an error (`turn_off`) | Close the owned PR as today.        | `ErrActionSkipped` on success     |
| `mergeable` is `true`                                   | Keep the current fix.               | `ErrActionPending`                |
| `mergeable` is `null`                                   | Wait for the next evaluation.       | `ErrActionPending`                |
| `mergeable` is `false`                                  | Rerun the edits on the latest base. | `ErrActionPending` after the push |

Check `pr.Mergeable` for `nil` first. The Go client's `GetMergeable()` also
returns `false` while GitHub is still checking.

If an edit could discard unrelated changes, leave the PR for manual review. For
a conflicting whole-file replacement (`minder.content`) or deletion, return
`ErrActionFailed` with the filename and reason. Keep the existing failure for an
empty fix.

Push one new commit to the same branch only if its head still matches the
recorded SHA (compare-and-swap). If the head changed, return `ErrActionFailed`
without overwriting it. Save the new SHA after the push. If saving fails, the
next evaluation sees a head mismatch and leaves the PR for a maintainer.

## Existing PRs

Older records have a PR number but no saved head. Leave those PRs open for a
maintainer to finish manually. Track ownership from the next PR Minder opens.

## Example PR comments

Follow [Minder's review comment pattern][comments]. Post once when work starts.

> This PR conflicts with `main`. I'm applying the fix again on `7a69fa0`.

Edit that comment after a successful push.

> Updated this PR to `94f0da1` on top of `7a69fa0`. The fix is ready for review.

If a contributor pushed first, explain why the update stopped.

> The branch moved from `182fc4b` to `45ac612` during the update. I left your
> commit in place.

[Dependabot]:
  https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/manage-your-dependency-security/manage-dependabot-prs
[Renovate]: https://docs.renovatebot.com/updating-rebasing/
[get-pr]: https://docs.github.com/en/rest/pulls/pulls#get-a-pull-request
[comments]:
  https://github.com/mindersec/minder/blob/96268153322e835c6d1a072b4b9fd8bf95043e66/internal/engine/eval/vulncheck/review.go#L353-L376
