# Refreshing an open remediation pull request

Draft for discussion ·
[Minder #2880](https://github.com/mindersec/minder/issues/2880)

## User story

A reviewer is looking at a Minder PR when someone edits the same file on the
target branch. If the fix still applies, the reviewer wants to see it on the new
base in the same PR. If a contributor has added a commit to the PR, they want
Minder to leave their work intact.

## Why the PR stays stale

At `ab1f3a2`, a repository push can trigger evaluation. When the rule still
fails and remediation is pending, `shouldRemediate` selects `do_nothing`. Even
if the PR action runs again, it only pushes when it finds no open PR.
[Action selection](https://github.com/mindersec/minder/blob/ab1f3a251f0a303d97615b5a736ba76d25d88fad/internal/engine/actions/actions.go#L177-L219)
·
[PR action](https://github.com/mindersec/minder/blob/ab1f3a251f0a303d97615b5a736ba76d25d88fad/internal/engine/actions/remediate/pull_request/pull_request.go#L380-L411)

A local test ran the action twice with an in-memory Git remote and a mocked
GitHub API. Between runs, `main` changed the same README line as the fix. Minder
returned the existing PR number. Its branch still pointed at the original
commit, whose parent was the old tip of `main`.

## Proposed behavior

Use the existing repository evaluation as the trigger. For an enabled
`pull_request` action with a pending PR, compare the evaluated branch and commit
from the
[Git checkpoint](https://github.com/mindersec/minder/blob/ab1f3a251f0a303d97615b5a736ba76d25d88fad/internal/engine/ingester/git/git.go#L87-L103)
with the base recorded when Minder last pushed. A change on another branch
requires no update. Before closing a PR for a passing rule, fetch the live PR
and apply the same ownership check as for a refresh. It must still target the
evaluated repository and branch, and its head ref and SHA must match Minder’s
record. If any value is missing or differs, leave the PR open. Dry runs make no
remote changes.

1. **Check ownership.** Alongside the PR number, save the base ref and SHA, head
   ref and exact commit Minder pushed. Fetch the open PR by number. Verify the
   repository and both refs. If the PR was closed or retargeted, stop. If the
   recorded head is missing or differs from the live head, leave the branch
   alone and explain why. A branch name or bot author alone cannot establish
   ownership. For PRs already open at rollout with only a stored number, ask a
   maintainer to rebase or finish the PR manually. Automatic refresh starts with
   PRs for which Minder recorded its push. A lookup error must never open a
   replacement PR.
2. **Check the fix.** Use a failing evaluation for the exact current base SHA.
   Replay Minder’s last commit on that base and compare the result with the
   freshly rendered fix. The
   [Git clone](https://github.com/mindersec/minder/blob/ab1f3a251f0a303d97615b5a736ba76d25d88fad/internal/providers/git/git.go#L58-L90)
   fetches a single branch at depth one, so fetch the verified PR head and its
   parent within the existing resource limits. If history is unavailable, report
   that on the PR. The automatic path covers a clean replay that matches a
   nonempty rendered fix. Conflicts are an open question below.
3. **Update the same branch.** Recheck the PR and base. If the base has moved
   again, reevaluate its latest tip. Use an atomic compare-and-swap push with
   Minder’s last published SHA as the expected old head. If the remote rejects
   that expectation, treat the branch as contributor-modified and stop. Never
   retry that rejection with an unconditional force push. On success, record the
   new base and head. Recheck the PR before reporting success because a head
   check cannot prevent a simultaneous retarget. If the target changed during
   the push, report the commit and its former base on the PR. Stop further
   writes and let the maintainer decide whether to keep or revert that commit.

Handle retries through repository evaluation. A transient failure leaves the PR
pending for the next evaluation. If a push times out, reread the head before
retrying. While the proposed commit is known, a matching head confirms success.
After a restart, an unrecognized head requires manual review. This can leave a
bot-authored update for a maintainer to verify, but avoids overwriting a
contributor’s work.

## What appears on the PR

Post “Updating this fix against `7a69fa0`” when work starts. Edit that comment
with the new commit or the reason the update stopped. For example, “Minder last
pushed `182fc4b`. The branch now points to `45ac612`, so I left it untouched.”

Reuse the bot’s
[existing comment pattern](https://github.com/mindersec/minder/blob/ab1f3a251f0a303d97615b5a736ba76d25d88fad/internal/engine/eval/vulncheck/review.go#L353-L376).
Keep the comment ID with the PR metadata. If a response is lost, look for the
bot-authored comment by its marker before retrying. Leave an uncertain creation
for review. A reporting failure never triggers another push.

## Questions for Evan

- **What should happen on a conflict?** Suppose the base changes a retry count
  and the fix enables a check on the same JSON line. Git can report a conflict
  even when both changes could coexist. A whole-file template could also erase
  the new retry count. Should Minder stop and name the file, show a regenerated
  diff for approval, or allow a rule to resolve that case?
- **When should an update run?** Automatic refresh keeps the PR current but may
  restart CI. Would reviewers prefer a comment such as `@minder rebase` instead,
  or as an explicit retry? A command would require write access and use the same
  checks.
- **Who controls the trigger?** Should the PR action provide one built-in
  behavior, or should a rule type author be able to select command-only updates?

[Trigger discussion](https://github.com/mindersec/minder/issues/2880#issuecomment-3967181387)
·
[Design request](https://github.com/mindersec/minder/issues/2880#issuecomment-4622699993)
