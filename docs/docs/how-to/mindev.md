---
title: Using Mindev to develop and debug rule types
sidebar_label: Develop and debug rule types
sidebar_position: 120
---

[Mindev](https://github.com/mindersec/minder/tree/main/cmd/dev) is a tool that
helps you develop and debug rule types for Minder. It provides a way to run rule
types locally and test them against your codebase.

While it contains more utilities, this guide focuses on using Mindev to develop
and debug rule types.

## Prerequisites

- [Go](https://golang.org/doc/install) installed on your machine
- [The gh CLI](https://cli.github.com/) installed on your machine

## Build Mindev

```bash
make build-mindev
```

## Run Mindev

```bash
mindev help
```

To see the available options for rule types, run:

```bash
mindev ruletype help
```

## Linting

`ruletype lint` will evaluate the rule, without running it against any external
resources. This will allow you to identify syntax errors quickly. To lint your
rule type, run:

```bash
mindev ruletype lint -r path/to/rule-type.yaml
```

This will give you basic validations on the rule type file.

## Running a rule type

`ruletype test` will execute a rule against an external resource. This will
allow you to test a single rule. You must provide a rule type to evaluate, the
profile to evaluate it in the context of, and the information about the entity
to evaluate.

The entity type must match the rule's `def.in_entity` type; the entity is
defined as a set of YAML properties in the entity file; for example, if you're
testing a rule type that's targetted towards a repository, the YAML must match
the repository schema.

To run a rule type, use the following command:

```bash
mindev ruletype test -e mindev ruletype test -e /path/to/entity -p /path/to/profile -r /path/to/rule
```

Where the flags are:

- `-e` or `--entity`: The path to the entity file
- `-p` or `--profile`: The path to the profile file
- `-r` or `--rule`: The path to the rule file
- `-o` or `--output`: The format of the remediation plan printed to stdout,
  `text` (default) or `json`. It does not change the other messages, which go
  to stderr. See [Previewing remediations](#previewing-remediations).

The entity could be the repository or the codebase you want to test the rule
type against.

The rule is the rule type definition you want to verify

And the profile is needed so we can specify the parameters and definitions for
the rule type.

## Entity

An entity in minder is the target in the supply chain that minder is evaluating.
In some cases, it may be the repository. Minder the minimal information needed
to evaluate the rule type.

The values needed must match an entity's protobuf definition. for instance, for
a repository entity, the following fields are required:

```yaml
---
github/repo_name: <name of the repo>
github/repo_owner: <owner of the repo>
github/repo_id: <upstream ID>
github/clone_url: <clone URL>
github/default_branch: <default branch>
is_private: <true/false>
is_fork: <true/false>
```

Minder is able to use these values to check the current state of the repository
and evaluate the rule type.

You can see examples of the schema for each entity in the
[entity examples](https://github.com/mindersec/minder/tree/main/cmd/dev/examples)
folder.

## Authentication

If the rule type requires authentication, you can use the following environment
variable:

```bash
export TEST_AUTH_TOKEN=your_token
```

You can use [`gh` (the GitHub CLI)](https://github.com/cli/cli) to produce a
GitHub auth token. For example:

```bash
TEST_AUTH_TOKEN=$(gh auth token) mindev ruletype test -e /path/to/entity -p /path/to/profile -r /path/to/rule
```

### Example

Let's evaluate if the `minder` repository has set up dependabot for golang
dependencies correctly.

We can get the necessary rule type from the
[minder rules and profiles repo](https://github.com/mindersec/minder-rules-and-profiles).

We'll create a file called `entity.yaml` with the following content:

```yaml
---
github/repo_name: minder
github/repo_owner: stacklok
github/repo_id: 624056558
github/clone_url: https://github.com/mindersec/minder.git
github/default_branch: main
is_private: false
is_fork: false
```

We'll use the readily available profile for dependabot for golang dependencies:

```yaml
---
# Simple profile showing off the dependabot_configured rule
version: v1
type: profile
name: dependabot-go-github-profile
display_name: Dependabot for Go projects
context:
  provider: github
alert: 'on'
remediate: 'off'
repository:
  - type: dependabot_configured
    def:
      package_ecosystem: gomod
      schedule_interval: daily
      apply_if_file: go.mod
```

This is already available in the
[minder rules and profiles repo](https://github.com/mindersec/minder-rules-and-profiles/blob/main/profiles/github/dependabot_go.yaml).

Let's set up authentication:

```bash
export AUTH_TOKEN=$(gh auth token)
```

Let's give it a try!

```bash
$ mindev ruletype test -e repo.yaml -p profiles/github/dependabot_go.yaml -r rule-types/github/dependabot_configured.yaml
Profile valid according to the JSON schema!
The rule type is valid and the entity conforms to it
```

The output shows that the rule type is valid and the entity conforms to it.
Meaning the `minder` repository has set up dependabot for golang dependencies
correctly.

## Previewing remediations

If the profile sets `remediate: dry_run`, `ruletype test` prints what the
remediation would do for an entity that fails the rule, without changing
anything. This works whatever `--log-level` is set to. For example, with the
`automatic_branch_deletion` rule type:

```bash
$ mindev ruletype test -e repo.yaml -p profile.yaml -r rule-types/github/automatic_branch_deletion.yaml
Profile valid according to the JSON schema!
Remediation plan (dry run):
  rest: PATCH https://api.github.com/repos/example/demo
    {"delete_branch_on_merge":true}
Message: Error on execute
Details: error evaluating rule type: evaluation failure: data does not match profile: for assertion 0, got false, want true
...
```

If the profile has more than one rule instance of the rule type, all of them
are evaluated and the plan lists the remediations for every failing one.

Use `-o json` to get the plan as a single JSON document on stdout, for example
to check it in a script. The other messages are written to stderr. The
document is printed even when nothing would be remediated:

```bash
$ mindev ruletype test -e repo.yaml -p profile.yaml -r rule-types/github/automatic_branch_deletion.yaml -o json 2>/dev/null
{
  "plans": [
    {
      "remediation": "rest",
      "request": {
        "method": "PATCH",
        "url": "https://api.github.com/repos/example/demo",
        "body": {
          "delete_branch_on_merge": true
        }
      }
    }
  ]
}
```

Plans are currently recorded for `rest` and `issue` remediations. Other
remediation types still log their dry-run output.

## Rego print

Mindev also has the necessary pieces set up so you can debug your rego rules.
e.g. `print` statements in rego will be printed to the console.

For more information on the rego print statement, the following blog post is a
good resource:
[Introducing the OPA print function](https://blog.openpolicyagent.org/introducing-the-opa-print-function-809da6a13aee)

## Testing with Starlark

In addition to evaluating rules against a single entity, `mindev test` is the supported mechanism for verifying rule behavior, and is designed for integration into CI/CD pipelines as well as standalone usage. It allows you to run comprehensive tests written in [Starlark](https://github.com/bazelbuild/starlark/blob/master/spec.md) (a Python-like configuration language) against your rule types, letting you mock external systems like GitHub REST/GraphQL APIs and Git filesystems.

For a full guide on testing rules, including CI setup and runtime builtin references, see [Testing Rules](./testing-rules.md).

You can run your Starlark tests using the following command:

```bash
mindev test /path/to/test.star
```

By default, `mindev test .` will recursively find and run all `*_test.star` files in the current directory and its subdirectories.

### Writing Starlark Tests

Test files use Starlark. A basic test file looks like this:

```python
# test_rule.star
def test_valid_case():
    # 1. Define the input entity
    entity = {
        "name": "minder",
        "owner": "mindersec",
        "default_branch": "main"
    }

    # 2. Mock external HTTP calls
    def mock_http():
        return {
            "/repos/mindersec/minder/branches/main/protection": body(json.encode({
                "enforce_admins": {"enabled": True}
            }))
        }

    # 3. Call the `eval` builtin to run the rule
    result = eval(
        rule="branch_protection_enforce_admins",
        entity=entity,
        profile={"enforce_admins": True},
        mock_http=mock_http()
    )

    # 4. Assert the result
    assert.eq(result["status"], "pass")
```

A failing case looks the same, with `"enabled": False` in the mock and `assert.eq(result["status"], "fail")`.

Starlark has no `assert` statement; use the predeclared `assert` module (`assert.eq`, `assert.true`, `assert.fails`, and others). See [Writing Assertions](./testing-rules.md#writing-assertions).

The `eval` builtin takes the following arguments:

**Required:**
- `rule`: The name or path of the rule type to evaluate (e.g. `"branch_protection_enforce_admins"`)

**Optional:**
- `entity`: The entity object dictionary to evaluate against
- `profile`: Profile configuration dictionary to evaluate rule parameters
- `params`: Rule parameters dictionary (matches the `param_schema`)
- `mock_http`: A dictionary mapping endpoint paths to mock HTTP responses created via `body()` or `code()`
- `mock_fs`: A dictionary mocking git filesystem contents for `git` ingest rules
- `data_sources`: A list of datasource YAML paths required by the rule
- `provider_traits_present`: A list of provider traits available to the test provider (defaults to all)

The return value of `eval` is a dictionary containing:
- `status`: `"pass"`, `"fail"`, `"skip"`, or `"error"`
- `message`: Detailed error or failure message (if any)
- `details`: Additional detail about the failure or error (if any)
- `output`: Evaluation output value (if any)

### JUnit Output

If you want to use the test output in CI/CD pipelines, you can generate a JUnit XML report:

```bash
mindev test . --junit-file report.xml
```

This will write the standard text output to your terminal, and output a structured `report.xml` file containing the test results.

## Conclusion

Mindev is a powerful tool that helps you develop and debug rule types for
Minder. It provides a way to run rule types locally and test them against your
codebase.
