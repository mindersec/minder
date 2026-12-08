# Managing Originated Entities from a Remediation -- Design

**Author:** Nakshatra Sharma
**Status:** Draft
**Related issue:**
[#6570](https://github.com/mindersec/minder/issues/6570)
(see also [#5376](https://github.com/mindersec/minder/issues/5376) and
[#2248](https://github.com/mindersec/minder/issues/2248))

---

## Abstract

Some entities only make sense in the context of another one: releases and
pull requests belong to a repository, and tags belong to an OCI repository.
Today these child entities get into Minder through provider webhooks or
manual registration. There's no way for a policy to say "I care about the
last three releases of this repository" and have Minder keep that set up to
date.

This doc proposes a new remediation type, `originate`. A rule using it
produces a list of entities, and Minder makes the children of the current
entity match that list. New entries are created and evaluated. Entries that
drop off the list are deleted, as long as no other rule still wants them and
a rule created them in the first place.

The API follows Evan's sketch in the
[issue comments](https://github.com/mindersec/minder/issues/6570). Most of
this doc covers what the sketch leaves open: when the remediation runs, how
we track which rule owns which entity, and how to split the work between
provider API calls and the database transaction. The last section is the
implementation plan, broken into PRs that can be reviewed one at a time.

Code links are pinned to
[`4f7a336a`](https://github.com/mindersec/minder/tree/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b).

## Summary of decisions

These are proposals for review, not settled decisions.

| Question from the issue | Proposed answer |
|---|---|
| What does "replace" mean? | Reconcile, don't recreate. Entities in both the old and new sets are left alone. |
| Two `originate` remediations on the same parent and type | They cooperate. Each rule instance claims the entities it wants, and an entity stays while it has at least one claim. The result is the union of the rules' lists. |
| One remediation, several entity types? | No. One `originate` block has one `type`. |
| When are derived entities validated? | When the rule type is created (static checks), and again at run time through the provider's property fetch and the existing validator registry. |
| Cross-provider origination | Not in v1. Children use the parent's provider. |
| Some desired entities can't be resolved | All or nothing. Nothing changes and the remediation reports an error. |

## Background

### What Minder already has

`entity_instances.originated_from` links a child to its parent, with
`ON DELETE CASCADE`
([`000090_entity_properties.up.sql`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/database/migrations/000090_entity_properties.up.sql#L13)).
Deleting a repository already deletes its releases and PRs. The column is
indexed
([`000121`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/database/migrations/000121_entity_instances_originated_from_idx.up.sql)),
and
[`ListEntitiesOriginatedFrom`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/database/query/entities.sql#L127-L134)
lists the children of a parent, filtered by type if needed.

Children are created in two places today:

- Provider webhooks. The GitHub release handler, for instance, publishes
  `TopicQueueOriginatingEntityAdd` / `TopicQueueOriginatingEntityDelete`
  with the repository as originator
  ([`handlers_releases.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/providers/github/webhook/handlers_releases.go#L77-L89)).
- `EntityCreator.CreateEntity` with `OriginatingEntityID` set
  ([`entity_creator.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/entities/service/entity_creator.go#L81-L196)).

Neither of these records *why* the child exists, and this feature needs that
information.

```mermaid
flowchart LR
    repo["Repository<br/>(parent)"]
    r1["Release v1.4.0"]
    r2["Release v1.3.2"]
    pr["Pull request #42"]
    wh(["GitHub webhook"])
    man(["minder entity register"])

    wh -- creates --> r1
    wh -- creates --> pr
    man -- creates --> r2
    r1 -- originated_from --> repo
    r2 -- originated_from --> repo
    pr -- originated_from --> repo
```

### Gaps in the current code

I went through the engine to see what the issue's sketch would need. Four
things stood out.

**Remediations only run when a rule starts failing.** `shouldRemediate`
returns `ActionCmdOn` on a transition to `FAILURE`, and `ActionCmdOff` or
`ActionCmdDoNothing` otherwise. Once a remediation has succeeded, repeated
failures do nothing
([`actions.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/engine/actions/actions.go#L177-L219)).
That works for "open a PR to fix the config", but not here. A new release
doesn't make "track the last three releases" fail. It just changes which
three releases are tracked.

**Rule output only exists on failure.** The Rego evaluator returns an empty
`EvaluationResult` when the rule passes and only reads `output` on the
failure path
([deny-by-default](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/engine/eval/rego/result.go#L88-L104),
[constraints](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/engine/eval/rego/result.go#L169-L189)).
The jq evaluator never sets `Output`
([`jq.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/engine/eval/jq/jq.go#L120)).

**Entity creation calls the provider before opening its transaction.**
`CreateEntity` calls `FetchAllProperties` first, then opens a transaction for
the insert
([`entity_creator.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/entities/service/entity_creator.go#L114-L174)).
The issue suggests doing the read-diff-write in one transaction. That works
for the database side, but we shouldn't keep a transaction open while
waiting on the GitHub API.

**New non-repository entities aren't evaluated.** `publishReconciliationEvent`
returns early for anything other than a repository
([`entity_creator.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/entities/service/entity_creator.go#L202-L205)),
and GitHub's creation defaults for releases, PRs and artifacts turn events off
([`entities.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/providers/github/entities.go#L63-L67)).
The remediation has to trigger the first evaluation itself.

## Proposal

### Rule type API

The rule type uses a new `originate` remediation, close to the sketch in the
issue:

```yaml
def:
  remediate:
    type: originate
    originate:
      # Entity type to create. Must be supported by the parent's provider.
      type: release
      # jq expression, evaluated against
      #   { "output": <rule output>, "entity": <parent properties> }
      # It must produce a stream of objects. Each object holds the
      # identifying properties of one child.
      entities: '.output.releases[]'
```

The jq input contains the parent's properties as well as the rule output.
Some expressions need them, for example to build a full image reference from
the repository name.

Here is a complete example that keeps the latest N published releases of a
GitHub repository. The GitHub API already returns releases newest first, so
the Rego only has to drop drafts and cut the list.

```yaml
version: v1
type: rule-type
name: track_latest_releases
display_name: Track the latest releases of a repository
short_failure_message: Could not determine latest releases
severity:
  value: info
def:
  in_entity: repository
  rule_schema:
    type: object
    properties:
      count:
        type: integer
        default: 3
  ingest:
    type: rest
    rest:
      endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/releases?per_page=20"
      parse: json
  eval:
    type: rego
    rego:
      type: deny-by-default
      def: |
        package minder

        import rego.v1

        default allow := true

        published := [r | some r in input.ingested; not r.draft]
        latest := array.slice(published, 0, input.profile.count)

        output := {"releases": [
          {
            "upstream_id": format_int(r.id, 10),
            "github/owner": input.properties["github/repo_owner"],
            "github/repo": input.properties["github/repo_name"],
          } |
          some r in latest
        ]}
  remediate:
    type: originate
    originate:
      type: release
      entities: '.output.releases[]'
```

The keys in each object (`upstream_id`, `github/owner`, `github/repo`) are the
ones the GitHub release fetcher already uses to look up a release
([`release.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/providers/github/properties/release.go#L80-L95)),
so no provider changes are needed for releases.

On the proto side, I'd add an `OriginateRemediation` message under
`RuleType.Definition.Remediate`, add `"originate"` to the allowed `type`
values
([`minder.proto`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/proto/minder/v1/minder.proto#L2867-L2872)),
and add a case to `NewRuleRemediator`
([`remediate.go`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/internal/engine/actions/remediate/remediate.go#L30-L100)).

```protobuf
message OriginateRemediation {
    // The entity type to create, e.g. "release".
    Entity type = 1 [(buf.validate.field).enum = {defined_only: true, not_in: [0]}];
    // jq expression producing one object of identifying properties per child.
    string entities = 2 [(buf.validate.field).string = {min_len: 1, max_len: 1024}];
}
```

### Validation

When a rule type with `originate` is created or updated:

- `originate.type` must be a known entity type and must differ from
  `in_entity`. A repository originating repositories invites loops, and I
  couldn't come up with a real use for it.
- `originate.entities` must compile as jq.
- The evaluator must be `rego`. Getting `jq` evaluators to produce output can
  be a follow-up.

There's already a place for these checks.
[#7134](https://github.com/mindersec/minder/pull/7134) added
`validateRemediationParams`, which runs on rule type create and update
([`service.go`](https://github.com/mindersec/minder/blob/bffd6ced0d4548ff2c23e627a3fe911ec65edd5c/pkg/ruletypes/service.go#L344-L365),
called at [L523](https://github.com/mindersec/minder/blob/bffd6ced0d4548ff2c23e627a3fe911ec65edd5c/pkg/ruletypes/service.go#L523)). It returns a
user-visible `InvalidArgument` error, so a bad config is rejected when it is
applied instead of being stored and failing on every evaluation. Today it only
handles pull request remediations. I'd extend it with an `originate` branch,
and put the checks in a small `ValidateOriginate` function next to
`ValidatePullRequestParams` in
[`internal/remediationparams`](https://github.com/mindersec/minder/blob/bffd6ced0d4548ff2c23e627a3fe911ec65edd5c/internal/remediationparams/remediationparams.go#L66-L79),
so the remediator can reuse the same code when it parses its config.

Provider support for the child type can only be checked at run time, against
a real parent. If `CreationOptions` returns `nil` there, the remediation
records an error instead of silently doing nothing.

### Tracking ownership

This is the biggest addition to the sketch. I'd add one table:

```sql
CREATE TABLE entity_originations (
    entity_id        UUID NOT NULL REFERENCES entity_instances(id) ON DELETE CASCADE,
    rule_instance_id UUID NOT NULL REFERENCES rule_instances(id) ON DELETE CASCADE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (entity_id, rule_instance_id)
);

CREATE INDEX entity_originations_rule_instance_idx
    ON entity_originations (rule_instance_id);
```

```mermaid
erDiagram
    entity_instances ||--o{ entity_instances : "originated_from"
    entity_instances ||--o{ entity_originations : "claimed by"
    rule_instances ||--o{ entity_originations : "claims"
    profiles ||--o{ rule_instances : "has"

    entity_originations {
        uuid entity_id PK
        uuid rule_instance_id PK
        timestamptz created_at
    }
```

A row means "this rule instance wants this entity to exist". Three rules
follow from that:

1. A remediation only adds or removes rows for its own rule instance.
2. An entity is deleted only when its last row goes away.
3. A child with **no** rows (from a webhook or manual registration) is never
   claimed or deleted by a remediation. If a rule wants it, the remediation
   counts it as present and leaves it as it is.

This covers the "do they fight?" question from the issue. Take two rules on
the same repository, one tracking the last three patch releases and one the
last two major releases:

```mermaid
flowchart TB
    subgraph rules["Rule instances on repo"]
        A["latest-3-patch"]
        B["latest-2-major"]
    end
    subgraph children["Release entities"]
        v210["v2.1.0"]
        v209["v2.0.9"]
        v208["v2.0.8"]
        v100["v1.0.0"]
        v090["v0.9.0<br/>(from webhook,<br/>no claims)"]
    end
    A -. claims .-> v210
    A -. claims .-> v209
    A -. claims .-> v208
    B -. claims .-> v210
    B -. claims .-> v100
```

`v2.1.0` is wanted by both rules, so it stays until both drop it. `v0.9.0`
came from the webhook and neither rule claims it, so no remediation touches
it.

I also looked at storing the rule instance ID as an entity property. That
avoids a migration, but an entity can have several owners and a property
holds one value, so we'd be encoding a list inside a property and parsing it
under a lock. A join table is easier to query and easier to get right.

### When it runs

`originate` doesn't fit the on/off model, so I'd treat it as a
*reconciling* remediation:

- It runs on every evaluation that ends in `SUCCESS` or `FAILURE`.
- It doesn't run on `ERROR` or `SKIPPED`. If ingestion failed we don't know
  the desired set, and deleting children because of a GitHub timeout would be
  a nasty surprise.
- The profile's remediate setting still applies. `off` does nothing,
  `dry_run` computes the diff and records it in the remediation metadata
  without writing anything, and `on` applies it.

```mermaid
flowchart TD
    start(["DoActions"]) --> rec{"Remediator is<br/>reconciling?"}
    rec -- no --> old["shouldRemediate()<br/>(unchanged)"]
    rec -- yes --> st{"Eval status"}
    st -- "ERROR / SKIPPED" --> skip["Do nothing"]
    st -- "SUCCESS / FAILURE" --> mode{"Profile setting"}
    mode -- off --> skip
    mode -- dry_run --> diff["Compute diff,<br/>record in metadata"]
    mode -- on --> apply["Reconcile children"]
```

In code, this is a check in `DoActions` before `shouldRemediate`. The
remediator opts in through a small interface (`Reconciling() bool`) instead of
`DoActions` checking the type name.

For output on passing evaluations, the Rego evaluator reads `output` on the
success path too. Existing rule types see no difference, because the actions
that read `Output` today only run on failure.

### Reconciliation

For a parent `P`, rule instance `R` and child type `T`:

```mermaid
sequenceDiagram
    autonumber
    participant Eng as Engine (DoActions)
    participant Rem as originate remediator
    participant Prov as Provider (GitHub)
    participant DB as Postgres
    participant Bus as Event bus

    Eng->>Rem: Do(turn_on, P, eval output)
    Rem->>Rem: run jq on {output, entity}
    Rem->>DB: list children of P of type T (with properties)
    loop each desired child not already stored
        Rem->>Prov: FetchAllProperties
        Rem->>Rem: validate, get entity name
    end
    Note over Rem,Prov: any failure here: stop, change nothing
    Rem->>DB: BEGIN
    Rem->>DB: SELECT P FOR UPDATE
    Rem->>DB: re-read children of P and claims of R
    Rem->>DB: insert new children and claims
    Rem->>DB: remove R's stale claims
    Rem->>DB: delete children with no claims left
    Rem->>DB: COMMIT
    Rem->>Bus: publish execute.entity.event for each new child
    Rem-->>Eng: metadata {created, claimed, released, deleted}
```

**Step 1: resolve the desired set (no transaction).** Run the jq expression.
Compare each result against the stored identifying properties of `P`'s
existing children of type `T`. Only the ones that aren't stored need provider
work: `FetchAllProperties`, the validator registry, and `GetEntityName`. This
is the same work `CreateEntity` does today before it opens its transaction. If
any of these calls fail, stop and report the error without changing anything.

Most evaluations should end here with nothing to fetch. "The last three
releases" usually doesn't change between two evaluations.

**Step 2: apply the diff (one transaction).**

1. `SELECT ... FOR UPDATE` on `P`'s row. A webhook and the reminder can
   evaluate the same repository at the same moment, and without the lock both
   could insert the same release.
2. Re-read `P`'s children of type `T` and `R`'s claims. Something may have
   changed since step 1.
3. For each desired child:
   - not stored: insert it with `originated_from = P`, store its properties,
     add a claim for `R`;
   - stored with other rules' claims: add `R`'s claim if missing;
   - stored with no claims: leave it alone.
4. For each child that `R` claims but no longer wants: remove `R`'s claim, and
   if that was the last claim, delete the entity and its properties.

If step 2 finds a child that wasn't there in step 1 and wasn't resolved, the
transaction is rolled back and the remediation returns a retryable error.
That should be rare.

**Step 3: after commit.** Publish `TopicQueueEntityEvaluate` for each new
child. If that fails, log it and move on. The entity exists and will be
evaluated on the next refresh, which is how `CreateEntity` already treats
event failures.

### Cleaning up when a rule is removed

The cascade on `rule_instance_id` removes claims when a rule instance is
deleted, but it leaves the claimed entities behind with no claims. Those were
created by a rule, so they should be deleted too.

Rule instances are removed in
[`DeleteNonUpdatedRules`](https://github.com/mindersec/minder/blob/4f7a336a02ec22a0bac1c4d08bbb3c946b554c2b/pkg/profiles/service.go#L286)
during a profile update, and through the `profiles` cascade when a profile is
deleted. In both places, before the rule instances go, the same transaction
deletes the entities whose only claims belong to those rule instances. This
is one new sqlc query:

```sql
-- name: DeleteEntitiesOnlyClaimedByRules :exec
DELETE FROM entity_instances e
WHERE e.id IN (
    SELECT o.entity_id FROM entity_originations o
    WHERE o.rule_instance_id = ANY(sqlc.arg(rule_ids)::uuid[])
)
AND NOT EXISTS (
    SELECT 1 FROM entity_originations o2
    WHERE o2.entity_id = e.id
      AND o2.rule_instance_id <> ALL(sqlc.arg(rule_ids)::uuid[])
);
```

### Guard rails

- **Size limit.** A bad jq expression could ask for thousands of entities. I'd
  cap each remediation at 100 children to start, configurable on the server,
  and fail the remediation if the cap is exceeded.
- **No self-origination.** Rule type validation blocks `in_entity == type`.
  Longer cycles are possible in theory and are listed in the open questions.
- **Visible results.** The remediation metadata records the counts of created,
  claimed, released and deleted entities, so users can see what happened in
  `minder history` without reading server logs.

## Implementation plan

I'd like to land this as a series of small PRs, each of which works on its
own and can be reviewed separately. Each one only adds or changes code paths
that nothing uses until PR 6, so main stays stable throughout.

```mermaid
flowchart LR
    p1["1. Migration +<br/>sqlc queries"]
    p2["2. Split<br/>EntityCreator"]
    p3["3. Rego output<br/>on success"]
    p4["4. Proto +<br/>validation"]
    p5["5. originate<br/>remediator"]
    p6["6. Reconciling hook<br/>in DoActions"]
    p7["7. Cleanup on rule /<br/>profile removal"]
    p8["8. Docs + example<br/>rule type"]

    p1 --> p5
    p2 --> p5
    p3 --> p6
    p4 --> p5
    p5 --> p6
    p1 --> p7
    p6 --> p8
    p7 --> p8
```

**PR 1: Ownership table and queries.**
- Add migration `000123_entity_originations` (up and down) in
  `database/migrations/`.
- Add `database/query/entity_originations.sql` with `AddEntityOrigination`,
  `DeleteEntityOrigination`, `ListOriginationsByRuleAndParent`,
  `CountOriginationsForEntity` and `DeleteEntitiesOnlyClaimedByRules`.
- Run `make sqlc`.
- Tests: migration up/down, plus query tests against the test database,
  including cascade behaviour when an entity or a rule instance is deleted.

**PR 2: Split `EntityCreator`.**
- Split `CreateEntity` into `Resolve` (provider fetch, validation, name) and
  `PersistInTx` (insert, properties, originated_from) in
  `internal/entities/service/entity_creator.go`.
- `CreateEntity` calls both in turn, so existing callers don't change.
- Regenerate the mock (`make mock`).
- Tests: the existing `entity_creator` tests should pass unchanged, plus new
  tests for each half.

**PR 3: Rego output on success.**
- In `internal/engine/eval/rego/result.go`, read `output` on the success path
  for both deny-by-default and constraints.
- Tests: table tests for success with and without `output`, and a check that
  existing failure output is unchanged.

**PR 4: API and validation.**
- Add `OriginateRemediation` to `proto/minder/v1/minder.proto` and `"originate"`
  to the allowed types, then run `make buf`.
- Add `ValidateOriginate` to `internal/remediationparams` (`in_entity != type`,
  jq compiles, rego evaluator), and call it from `validateRemediationParams` in
  `pkg/ruletypes/service.go`.
- Tests: table tests for `ValidateOriginate`, plus create and update cases in
  `pkg/ruletypes/service_test.go` and `handlers_ruletype_test.go` checking that
  an invalid `originate` block returns `InvalidArgument`.

**PR 5: The remediator.**
- New package `internal/engine/actions/remediate/originate/` with the
  resolve / diff / apply logic described above, the size limit, and
  `dry_run` support.
- Wire it into `NewRuleRemediator`. It needs the store, `EntityCreator`,
  properties service and event publisher, which means adding these to the
  `RuleActionsEngine` constructor.
- Tests, using the mock store and a mock provider:
  - empty to N children (all created, evaluation events published);
  - N to N (no provider calls, no writes);
  - list shifts by one (one created, one deleted);
  - two rules sharing a child (released by one, kept by the other);
  - unclaimed webhook child (never deleted);
  - provider fetch failure (nothing written);
  - size limit exceeded;
  - `dry_run` (diff in metadata, nothing written).

**PR 6: Reconciling remediations in `DoActions`.**
- Add the `Reconciling()` interface and the branch shown in the flowchart in
  `internal/engine/actions/actions.go`.
- Tests: a reconciling remediator runs on repeated `SUCCESS` and on repeated
  `FAILURE`, never runs on `ERROR` or `SKIPPED`, and non-reconciling
  remediators behave exactly as before.

**PR 7: Cleanup on rule and profile removal.**
- Call `DeleteEntitiesOnlyClaimedByRules` before `DeleteNonUpdatedRules` in
  `pkg/profiles/service.go`, and in the profile delete path, inside the
  existing transaction.
- Tests: removing a rule deletes only its sole-claimed children, and deleting a
  profile does the same for all its rules.

**PR 8: Docs and example.**
- Document `originate` in the rule type reference under `docs/` and add a
  how-to page.
- Add `track_latest_releases` (the example above) to
  `minder-rules-and-profiles`.
- End-to-end check against a test repository: publish a release, check that
  the oldest tracked release is removed and the new one is evaluated.

## Alternatives considered

**Last writer wins per parent and type.** This is the v1 suggestion in the
issue: a second `originate` rule for the same parent and type replaces the
first one's set. It's simpler and doesn't need a new table. The downside is
that two reasonable policies would undo each other on every evaluation, and a
rule could delete children that came from webhooks. The table is small, so I
think it's worth adding now rather than migrating later.

**Enroll everything and filter at evaluation.** This is the alternative listed
in the issue. It's fine for small repositories, but it doesn't scale to
projects with hundreds of old releases, and it keeps entities around that no
policy cares about.

**A separate "originator" section in the rule type.** Origination could live
in its own top-level block instead of being a remediation, which would avoid
special-casing the trigger logic. However, it adds a new concept to profiles,
and the existing remediate `on` / `off` / `dry_run` switch is exactly the
control users would want here. I went with a remediation, but this is the
choice I'm least sure about and I'd like opinions on it.

## Open questions

- Should a remediation **adopt** an unclaimed child it wants (for example, a
  release the webhook created), so it can delete that child later? I said no
  to be safe, but it means webhook-created children never age out this way.
- If a claimed child is deleted upstream, the webhook delete path removes it
  and the claim goes with it. Is that enough for providers without webhooks,
  or should step 1 also notice children that the provider returns as not
  found?
- Is 100 a reasonable default cap?
- Do we need to catch longer origination cycles (A → B → A) in v1?
- Should the jq output be allowed to include non-identifying properties, to
  save a provider call? I left it out so validation stays in one place.
