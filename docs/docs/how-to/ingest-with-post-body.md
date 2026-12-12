---
title: Ingesting data with POST bodies
sidebar_position: 105
---

Most Minder examples ingest data using `GET` requests to REST endpoints. Some
APIs, such as the GitHub v4 GraphQL API, require a `POST` request with a JSON
body. This page shows how to configure Minder to send `POST` requests during
rule-type ingestion, and how to use profile parameters to customize the request.

For POST bodies in [data sources](../understand/data_sources.md), see the
`graphql` example there, which uses `method: POST` with `body_from_field`.

## Rule type: POST body ingestion

A rule type can ingest data with any HTTP method by setting `method` and `body`
on the `rest` ingest configuration. The endpoint and body are Go templates, so
they can reference the evaluated entity (`{{ .Entity }}`) and the rule
parameters supplied by the profile (`{{ .Params }}`).

The following rule type checks whether the default branch of a repository
requires a pull request before changes can be merged, using the GitHub v4
GraphQL API:

```yaml
---
version: v1
type: rule-type
name: default_branch_pr_required
context:
  provider: github
description: |
  Verifies that the default branch of a repository requires a pull request
  before changes can be merged.
guidance: |
  Enable branch protection on the default branch so that a pull request is
  required before merging.
def:
  in_entity: repository
  rule_schema:
    type: object
    properties:
      branch:
        type: string
        description: The branch to check.
  ingest:
    type: rest
    rest:
      method: POST
      endpoint: /graphql
      parse: json
      body: |
        {
          "query": "query { repository(owner: \"{{ .Entity.Owner }}\", name: \"{{ .Entity.Name }}\") { defaultBranchRef { name } branchProtectionRule { requiresApprovingReviews } } }"
        }
  eval:
    type: jq
    jq:
      - ingested:
          def: '.data.repository.defaultBranchRef.name'
        profile:
          def: '.branch'
      - ingested:
          def: '.data.repository.branchProtectionRule.requiresApprovingReviews'
        profile:
          def: true
```

Key points:

- `method: POST` sends a POST request instead of the default GET.
- `endpoint: /graphql` is appended to the provider's base URL (for GitHub,
  `https://api.github.com/graphql`).
- `body` is the JSON request body. It is a Go template, so `{{ .Entity.Owner }}`
  and `{{ .Entity.Name }}` are filled in per repository. Newlines in the body
  are collapsed, which is handy for GraphQL queries.
- `parse: json` parses the response as JSON so it can be evaluated with `jq`.

## Using profile parameters in the request

The `body` and `endpoint` templates can also reference `{{ .Params }}`, which
contains the parameters supplied in the profile for this rule. This lets you
customize the request without changing the rule type.

For example, to make the queried branch configurable, expose it as a parameter
and reference it in the body:

```yaml
  ingest:
    type: rest
    rest:
      method: POST
      endpoint: /graphql
      parse: json
      body: |
        {
          "query": "query { repository(owner: \"{{ .Entity.Owner }}\", name: \"{{ .Entity.Name }}\") { defaultBranchRef { name } branchProtectionRule { requiresApprovingReviews } } }"
        }
```

Then in the profile, set the parameter:

```yaml
repository:
  - type: default_branch_pr_required
    params:
      branch: main
    def: {}
```

The value of `params.branch` is available as `{{ .Params.branch }}` in the
ingest endpoint and body templates.

## See also

- [Rule type reference](../ref/formats/ruletype.mdx) for the full `ingest`
  schema.
- [Data sources](../understand/data_sources.md) for POST body examples in data
  sources.
- [Writing rules using JQ](./writing-rules-in-jq.md) for an example of
  evaluating ingested JSON data.
