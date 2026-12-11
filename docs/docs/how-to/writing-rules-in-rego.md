---
title: Writing rules using Rego
sidebar_position: 110
---

Minder's policy engine is able to use pluggable drivers for evaluating rules.
Rego is a language specifically designed for expressing policies in a clear and
concise manner. Its declarative syntax makes it an excellent choice for defining
policy logic. In the context of Minder, Rego plays a central role in crafting
rule types, which are used to enforce security policies.

## Migrating to Rego V1

New Rego definitions should use Rego V1. Include `import rego.v1` and use V1
syntax, including the `if` keyword for rule bodies and `contains` for partial
set rules.

Minder continues to evaluate existing Rego V0 rule types during the migration
period and returns a warning when a V0 rule type is created or updated.
Operators can enable `rego_v1_refuse_v0` after confirming that their rule types
have been migrated. When enabled, Minder rejects V0-only definitions.

To migrate a rule type that still contains Rego V0 syntax:

1. Copy the contents of `def.eval.rego.def` into a temporary `.rego` file.
2. Format the policy with OPA's V0-to-V1 migration mode:

   ```bash
   opa fmt --v0-v1 --write policy.rego
   ```

3. Replace the `def.eval.rego.def` block in the rule type YAML with the
   formatted policy. The formatter adds the required V1 syntax and replaces
   `future.keywords` imports where appropriate.
4. Validate the updated rule type before publishing it:

   ```bash
   ./bin/mindev ruletype lint -r path/to/rule-type.yaml
   ```

Review the formatted policy before publishing it, especially rules that use
partial sets or functions. For more detail, see OPA's
[Rego V0 to V1 migration guide](https://www.openpolicyagent.org/docs/v0-upgrade/).

## Writing rule types in Minder

{/* TODO: this is common between the rego and jq docs. Move somewhere common? */}

Minder
[organizes policies into rule types](../understand/key_concepts.md#rule-types),
each with specific sections defining how policies are ingested, evaluated, and
acted upon. Rule types are then called within profiles to express the security
posture of your organization. Let's delve into the essential components of a
Minder rule type:

- Ingesting data: Fetching relevant data, often from external sources like
  GitHub API.

- Evaluation: Applying policy logic to the ingested data. Minder offers a set of
  engines to evaluate data: `jq` and `rego` being general-purpose engines, while
  `vulncheck` and `homoglyphs` are more use case-specific ones.

- Remediation and alerting: Taking actions or providing notifications based on
  evaluation results. E.g. creating a pull request or generating a GitHub
  security advisory.

## Rego evaluation types

With Rego being a flexible policy language, it allowed us to express policy
checks via different constructs. We chose to implement two in Minder:

- **deny-by-default**: Checks for an allowed boolean being set to true, and
  denies the policy if it's not the case.

- **constraints**: Checks for violations in the given policy. This allows us to
  express the violations and output them in a user friendly-manner.

Note that these are known patterns in the OPA community, so we're not doing
anything out of the ordinary here. Instead, we leverage best practices that have
already been established.

## Rego input

Rego policies read the following fields from `input`:

| Field              | Contents                                                                                   |
| ------------------ | ------------------------------------------------------------------------------------------ |
| `input.profile`    | The rule's `def` values from the profile, validated against the rule type's `rule_schema`. |
| `input.params`     | The rule's `params` values from the profile, validated against the `param_schema`.         |
| `input.ingested`   | The data fetched by the rule type's ingester.                                              |
| `input.properties` | The entity's properties, as reported by the provider.                                      |

`params` are also available to ingesters, for example as `{{ .Params.x }}` in a
REST ingester's endpoint. Use them for settings that change what is ingested,
and `def` for settings that only change how the ingested data is evaluated.

When a profile sets no `params`, `input.params` is an empty object, so a rule
can fall back to a default:

```rego
branch := object.get(input.params, "branch", "main")
```

## Custom Rego functions

Given the context in which Minder operates, we did need to add some custom
functionality that OPA doesn't provide out of the box. Namely, we added the
following custom functions:

- **file.exists(filepath)**: Verifies that the given filepath exists in the Git
  repository, returns a boolean.

- **file.read(filepath)**: Reads the contents of the given file in the Git
  repository and returns the contents as a string.

- **file.ls(directory)**: Lists files in the given directory in the Git
  repository, returning the filenames as an array of strings.

- **file.ls_glob(pattern)**: Lists files in the given directory in the Git
  repository that match the given glob pattern, returning matched filenames as
  an array of strings.

- **file.http_type(filepath)**: Determines the HTTP (MIME) content type of the
  given file by
  [examining the first 512 bytes of the file](https://mimesniff.spec.whatwg.org/).
  It returns the content type as a string.

- **file.walk(path)**: Walks the given path (directory or file) in the Git
  repository and returns a list of paths to all regular files (not directories)
  as an array of strings.

- **github_workflow.ls_actions(directory)**: Lists all actions in the given
  GitHub workflow directory, returning the actions references as an array of
  strings.

- **parse_yaml**: Parses a YAML string into a JSON object. This implementation
  uses https://gopkg.in/yaml.v3, which avoids bugs when parsing `"on"` as an
  object _key_ (for example, in GitHub workflows).

- **jq.is_true(object, query)**: Evaluates a jq query against the specified
  object, returning `true` if the query result is a true boolean value, andh
  `false` otherwise.

- **file.archive(paths)**: Builds a `.tar.gz` format archive containing all
  files under the given paths. Returns the archive contents as a (binary)
  string.

- **file.deps(path)**: Extracts dependencies from a file or directory in the
  ingested Git tree. The result is a Protobom SBOM with package records in
  `node_list.nodes`. Package details include `name` and `version` when
  available. The result contains no dependency relationships.

In addition, when operating in a pull request context, `base_file` versions of
the `file` operations are available for accessing the files in the base branch
of the pull request. The `file` versions of the operations operate on the head
(proposed changes) versions of the files in a pull request context.

In addition, most of the
[standard OPA functions are available in the Minder runtime](https://www.openpolicyagent.org/docs/latest/policy-reference/#built-in-functions).

### Compare dependencies in a pull request

With the `git` ingester, `file.deps(path)` scans the head of the pull request
and `base_file.deps(path)` scans its base branch. If `go.mod` exists on both
branches, compare package name and version pairs to find dependencies that were
added or changed.

```rego
head_dependencies := {[dep.name, dep.version] |
    some dep in file.deps("go.mod").node_list.nodes
}

base_dependencies := {[dep.name, dep.version] |
    some dep in base_file.deps("go.mod").node_list.nodes
}

added_or_changed := head_dependencies - base_dependencies
```

If the file may be missing on either branch, check it with `file.exists` or
`base_file.exists` before calling the corresponding dependency function.

### Dependency data

Each entry in `node_list.nodes` looks like this:

```json
{
  "id": "<new UUID on each call>",
  "name": "golang.org/x/crypto",
  "version": "0.31.0",
  "identifiers": { "1": "pkg:golang/golang.org/x/crypto@0.31.0" },
  "properties": [{ "name": "sourceFile", "data": "go.mod" }]
}
```

- Match packages by `name` and `version`, not `id`. The ecosystem is only in the
  package URL, e.g. `startswith(dep.identifiers["1"], "pkg:npm/")`. There are no
  line numbers.
- The functions need the `git` ingester, and `base_file.deps` only works for
  `pull_request` entities.
- Versions: Go drops the `v`, `go.mod` adds a `stdlib` package, and a range like
  `>=5.3.1` reports its lower bound.
- The scan runs offline and skips files over 1 MiB.
- **If the path is missing or the scan fails, the call is undefined, not an
  error.** In a `constraints` rule that means no violations, so the rule passes.

## Example: CodeQL-enabled check

CodeQL is a very handy tool that GitHub provides to do static analysis on
codebases. In this scenario, we'll see a rule type that verifies that it's
enabled via a GitHub action in the repository.

```yaml
---
version: v1
type: rule-type
name: codeql_enabled
context:
  provider: github
description: Verifies that CodeQL is enabled for the repository
guidance: |
  CodeQL is a tool that can be used to analyze code for security vulnerabilities.
  It is recommended that repositories have some form of static analysis enabled
  to ensure that vulnerabilities are not introduced into the codebase.

  To enable CodeQL, add a GitHub workflow to the repository that runs the
  CodeQL analysis.

  For more information, see
  https://docs.github.com/en/code-security/secure-coding/automatically-scanning-your-code-for-vulnerabilities-and-errors/configuring-code-scanning#configuring-code-scanning-for-a-private-repository
def:
  # Defines the section of the pipeline the rule will appear in.
  # This will affect the template used to render multiple parts
  # of the rule.
  in_entity: repository
  # Defines the schema for writing a rule with this rule being checked
  rule_schema:
    type: object
    properties:
      languages:
        type: array
        items:
          type: string
        description: |
          Only applicable for remediation. Sets the CodeQL languages to use in the workflow.
          CodeQL supports 'c-cpp', 'csharp', 'go', 'java-kotlin', 'javascript-typescript', 'python', 'ruby', 'swift'
      schedule_interval:
        type: string
        description: |
          Only applicable for remediation. Sets the schedule interval for the workflow.
    required:
      - languages
      - schedule_interval
  # Defines the configuration for ingesting data relevant for the rule
  ingest:
    type: git
    git:
      branch: main
  # Defines the configuration for evaluating data ingested against the given profile
  eval:
    type: rego
    rego:
      type: deny-by-default
      def: |
        package minder

        import rego.v1

        default allow := false

        allow if {
            # List all workflows
            workflows := file.ls("./.github/workflows")

            # Read all workflows
            some w
            workflowstr := file.read(workflows[w])

            workflow := yaml.unmarshal(workflowstr)

            # Ensure a workflow contains the codel-ql action
            some i
            steps := workflow.jobs.analyze.steps[i]
            startswith(steps.uses, "github/codeql-action/analyze@")
        }
  # Defines the configuration for alerting on the rule
  alert:
    type: security_advisory
    security_advisory:
      severity: 'medium'
```

The rego evaluation uses the `deny-by-default` type. It'll set the policy as
successful if there is a GitHub workflow that instantiates
`github/codeql-action/analyze`.

## Example: no 'latest' tag in Dockerfile

In this scenario, we'll explore a rule type that verifies that a Dockerfile does
not use the `latest` tag.

```yaml
---
version: v1
type: rule-type
name: dockerfile_no_latest_tag
context:
  provider: github
description:
  Verifies that the Dockerfile image references don't use the latest tag
guidance: |
  Using the latest tag for Docker images is not recommended as it can lead to unexpected behavior.
  It is recommended to use a checksum instead, as that's immutable and will always point to the same image.
def:
  # Defines the section of the pipeline the rule will appear in.
  # This will affect the template used to render multiple parts
  # of the rule.
  in_entity: repository
  # Defines the schema for writing a rule with this rule being checked
  # In this case there are no settings that need to be configured
  rule_schema: {}
  # Defines the configuration for ingesting data relevant for the rule
  ingest:
    type: git
    git:
      branch: main
  # Defines the configuration for evaluating data ingested against the given profile
  # This example verifies that image in the Dockerfile do not use the 'latest' tag
  # For example, this will fail:
  # FROM golang:latest
  # These will pass:
  # FROM golang:1.21.4
  # FROM golang@sha256:337543447173c2238c78d4851456760dcc57c1dfa8c3bcd94cbee8b0f7b32ad0
  eval:
    type: rego
    rego:
      type: constraints
      def: |
        package minder

        import rego.v1

        violations contains {"msg": msg} if {
          # Read Dockerfile
          dockerfile := file.read("Dockerfile")

          # Find all lines that start with FROM and have the latest tag
          from_lines := regex.find_n("(?m)^(FROM .*:latest|FROM --platform=[^ ]+ [^: ]+|FROM (?!scratch$)[^: ]+)( (as|AS) [^ ]+)?$", dockerfile, -1)
          from_line := from_lines[_]

          msg := sprintf("Dockerfile contains 'latest' tag in import: %s", [from_line])
        }
  # Defines the configuration for alerting on the rule
  alert:
    type: security_advisory
    security_advisory:
      severity: 'medium'
```

This leverages the constraints Rego evaluation type, which will output a failure
for each violation that it finds. This is handy for usability, as it will tell
us exactly the lines that are not in conformance with our rules.

## Example: security advisories check

This is a more complex example. Here, we'll explore a rule type that checks for
open security advisories in a GitHub repository.

```yaml
---
version: v1
type: rule-type
name: no_open_security_advisories
context:
  provider: github
description: |
  Verifies that a repository has no open security advisories based on a given severity threshold.

  The threshold will cause the rule to fail if there are any open advisories at or above the threshold.
  It is set to `high` by default, but can be overridden by setting the `severity` parameter.
guidance: |
  Ensuring that a repository has no open security advisories helps maintain a secure codebase.

  This rule will fail if the repository has unacknowledged security advisories.
  It will also fail if the repository has no security advisories enabled.

  Security advisories that are closed or published are considered to be acknowledged.

  For more information, see the [GitHub documentation](https://docs.github.com/en/code-security/security-advisories/working-with-repository-security-advisories/about-repository-security-advisories).
def:
  in_entity: repository
  rule_schema:
    type: object
    properties:
      severity:
        type: string
        enum:
          - unknown
          - low
          - medium
          - high
          - critical
        default: high
    required:
      - severity
  ingest:
    type: rest
    rest:
      endpoint: '/repos/{{.Entity.Owner}}/{{.Entity.Name}}/security-advisories?per_page=100&sort=updated&order=asc'
      parse: json
      fallback:
        # If we don't have advisories enabled, we'll get a 404
        - http_code: 404
          body: |
            {"fallback": true}
  eval:
    type: rego
    rego:
      type: constraints
      violation_format: json
      def: |
        package minder

        import rego.v1

        severity_to_number := {
          null: -1,
          "unknown": -1,
          "low": 0,
          "medium": 1,
          "high": 2,
          "critical": 3,
        }

        default threshold := 1

        threshold := severity_to_number[input.profile.severity] if input.profile.severity != null

        above_threshold(severity, threshold) if {
          severity_to_number[severity] >= threshold
        }

        had_fallback if {
          input.ingested.fallback
        }

        violations contains {"msg": "Security advisories not enabled."} if {
          had_fallback
        }

        violations contains {"msg": "Found open security advisories in or above threshold"} if {
          not had_fallback

          some adv in input.ingested

          # Is not withdrawn
          adv.withdrawn_at == null

          adv.state != "closed"
          adv.state != "published"

          # We only care about advisories that are at or above the threshold
          above_threshold(adv.severity, threshold)
        }
  alert:
    type: security_advisory
    security_advisory:
      severity: 'medium'
```

This verifies that a repository does not have untriaged security advisories
within a given severity threshold. Thus ensuring that the team is actively
taking care of the advisories and publishing or closing them depending on the
applicability.

## Example: minimum dependency versions in pull requests

This rule type fails a pull request that adds a dependency, or changes one, to a
version below the minimum set in the profile. It compares the head of the pull
request with its base branch, so a dependency that the pull request doesn't
change is ignored, even if its version is below the minimum.

```yaml
---
version: v1
release_phase: alpha
type: rule-type
name: pr_dependency_minimum_version
display_name: Dependencies in pull requests meet minimum versions
short_failure_message: A dependency is below its minimum version
severity:
  value: medium
context:
  provider: github
description: |
  Verifies that a pull request doesn't add or change a dependency to a version
  below the minimum set in the profile.
guidance: |
  This pull request adds or changes a dependency to a version below the minimum
  that the project requires. Update the dependency to at least the minimum
  version listed in the failure details.
def:
  # Evaluate each pull request
  in_entity: pull_request
  rule_schema:
    type: object
    properties:
      manifest:
        type: string
        description: |
          Dependency file or directory to scan, relative to the repository root.
        default: go.mod
      minimum_versions:
        type: object
        description: |
          Minimum version for each package, keyed by package name. Use semantic
          versions without a leading "v", for example "0.31.0".
        additionalProperties:
          type: string
    required:
      - minimum_versions
  # For a pull request, the git ingester clones both the head and the base branch
  ingest:
    type: git
    git: {}
  eval:
    type: rego
    rego:
      type: constraints
      def: |
        package minder

        import rego.v1

        manifest := object.get(input.profile, "manifest", "go.mod")

        head_dependencies contains [dep.name, dep.version] if {
            some dep in file.deps(manifest).node_list.nodes
        }

        base_dependencies contains [dep.name, dep.version] if {
            some dep in base_file.deps(manifest).node_list.nodes
        }

        violations contains {"msg": msg} if {
            some [name, version] in (head_dependencies - base_dependencies)
            minimum := input.profile.minimum_versions[name]
            semver.is_valid(version)
            semver.compare(version, minimum) < 0
            msg := sprintf("%s %s is below the minimum version %s", [name, version, minimum])
        }
  alert:
    type: pull_request_comment
    pull_request_comment:
      review_message: |
        This pull request adds or changes dependencies to versions below the
        project's minimum:

        {{ .EvalErrorDetails }}
```

If the manifest is new in the pull request, `base_file.deps` gives an empty set,
so every dependency in it is checked. If the pull request deletes the manifest,
there is nothing to check and the rule passes. `semver.is_valid` skips versions
that aren't semantic versions, such as the `1.24` of the `stdlib` package.

To use it, add the rule to the `pull_request` section of a profile:

```yaml
---
version: v1
type: profile
name: pr-dependency-minimums
context:
  provider: github
alert: 'on'
remediate: 'off'
pull_request:
  - type: pr_dependency_minimum_version
    def:
      manifest: go.mod
      minimum_versions:
        golang.org/x/crypto: '0.31.0'
```

## Linting

In order to enforce correctness and best practices for our rule types, we have a
command-line utility called
[mindev](https://github.com/mindersec/minder/tree/main/cmd/dev) that has a lint
sub-command.

You can run it by doing the following from the Minder repository:

```bash
./bin/mindev ruletype lint -r path/to/rule
```

This will show you a list of suggestions to fix in your rule type definition.

The Styra team released a tool called
[Regal](https://github.com/StyraInc/regal), which allows us to lint Rego
policies for best practices or common issues. We embedded Regal into our own
rule linting tool within mindev. So, running `mindev ruletype lint` on a rule
type that leverages Rego will also show you OPA-related best practices.

Conclusion

This introductory guide provides a foundation for leveraging Rego and Minder to
write policies effectively. Experiment, explore, and tailor these techniques to
meet the unique requirements of your projects.

Minder is constantly evolving, so don't be surprised if we soon add more custom
functions or even more evaluation engines! The project is in full steam and more
features are coming!

You can see a collection of rule types that we actively maintain in the
[minder-rules-and-profiles repo](https://github.com/mindersec/minder-rules-and-profiles)
