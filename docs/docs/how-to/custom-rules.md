---
title: Writing custom rule types
sidebar_position: 100
---

Minder's policy engine is flexible enough that you can write your own rule types
to check for specific settings in your supply chain. This guide will walk you
through the process of writing a custom rule type.

## Minder policies

Minder allows you to check and enforce that certain settings are set up for
several stages in your supply chain. To configure those settings, you need to
create a profile. This profile is composed of several rules that represent the
settings you want in your supply chain. These rules are actually instantiations
of another handy object for Minder called rule types. These rule types define
the nitty-gritty details of how the specific setting you care about will be
checked, how you'll be alerted when something goes out of order, and how it will
be automatically remediated.

You can browse a curated collection of rule types in the
[rules and profiles repository](https://github.com/mindersec/minder-rules-and-profiles).

Some of the rules include:

- Verifying if you have GitHub's secret scanning enabled
- Verifying if your artifacts are signed and verifiable on Sigstore
- Verifying that your branch protection settings are secure

## Rule types

Rule types aren't particularly complicated. They include the basic structure to
get an observed state, evaluate the rule based on that observed state, do
actions based on that state, and finally, give you some instructions in case you
want to manage things manually.

The Rule type object in YAML looks as follows:

```yaml
---
version: v1
type: rule-type
name: my_cool_new_rule
description: // Description goes here
guidance: // Guidance goes here
def:
  in_entity: repository  // what are we evaluating?
  param_schema: // parameters go here
  rule_schema: // rule definition schema goes here
  # Defines the configuration for ingesting data relevant for the rule
  ingest: // observed state gets fetched here
  eval: // evaluation goes here
  remediation: // fixing the issue goes here
  alert: // alerting goes here
```

The following are the components of a rule type:

- **description**: What does the rule do? This is handy to browse through rule
  types when building a profile.
- **guidance**: What do I do if this rule presents a “failure”? This is handy to
  inform folks of what to do in case they're not using automated remediations.
- **in_entity**: What are we evaluating? This defines the entity that's being
  evaluated. It could be repository, artifact, pull_request, and
  build_environment (coming soon).
- **param_schema**: Optional fields to pass to the ingestion (more on this
  later). This is handy if we need extra data to get the observed state of an
  entity.
- **rule_schema**: Optional fields to pass to the evaluation (more on this
  later). This is handy for customizing how a rule is evaluated.
- **ingest**: This step defines how we get the observed state for an entity. It
  could be a simple REST call, a cloning of a git repo, or even a custom action
  if it's a complex rule.
- **eval**: This is the evaluation stage, which defines the actual rule
  evaluation.
- **remediation**: How do we fix the issue? This defines the action to be taken
  when we need to fix an issue. This is what happens when you enable automated
  remediations.
- **alert**: How do we notify folks about the issue? This may take the form of a
  GitHub Security Advisory, but we'll support more alerting systems in the near
  future.

## Example: Automatically delete head branches

Let's write a rule type for checking that GitHub automatically deletes branches
after a pull request has been merged. While this is not strictly a security
setting, it is a good practice to keep your branches clean to avoid confusion.

### Ingestion / evaluation

The first thing we need to figure out is how to get the observed state of what
we want to evaluate on. This is the ingestion part.

Fortunately for us, GitHub keeps up-to-date and extensive documentation on their
APIs. A quick internet search leads us to the relevant
[Repositories API](https://docs.github.com/en/rest/repos/repos?apiVersion=2022-11-28#get-a-repository)
where we can see that a call to the `/repos/OWNER/REPO` endpoint gives us the
following key: `delete_branch_on_merge`.

So, by now we know that we may fetch this information via a simple REST call.

The ingestion piece would then look as follows:

```yaml
---
def:
  ...
  ingest:
    type: rest
    rest:
      endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}"
      parse: json
```

While you could hard-code the user/org and name of the repository you want to
evaluate, that kind of rule is not handy, especially if you want to enroll
multiple repositories in Minder. Thus, Minder has a templating system that
allows you to base multiple parts of the rule type on the entity you're
evaluating (remember the in_entity part of the rule type?). The fields you may
use are part of the entity's protobuf, which can be found in
[our documentation](../ref/proto.mdx#minder-v1-Repository).

You can set request headers in both `ingest.rest` and `remediate.rest`.
This example requests the raw contents of a file from GitHub.

```yaml
endpoint: "repos/{{.Entity.Owner}}/{{.Entity.Name}}/contents/README.md"
headers:
  - "Accept: application/vnd.github.raw+json"
```

Each header replaces the provider's default for that name. Repeat a name to
send multiple values. Leave `Authorization`, `Proxy-Authorization`,
`Private-Token`, `Host`, `Content-Length`, and `Transfer-Encoding` to the
provider and HTTP client. Minder rejects these headers in rules.

Now, we want to tell Minder what to actually evaluate from that state. This is
the evaluation step. In our case, we want to verify that delete_branch_on_merge
is set to true. For our intent, we have a very simple evaluation driver that
will do the trick just fine! That is the
[jq evaluation type](https://jqlang.github.io/jq/).

I understand this is not a setting that everybody would want, and, in fact, some
folks might want that setting to be off. This is something we can achieve with a
simple toggle. To do it, we need to add a rule_schema to our rule, which would
allow us to have a configurable setting in our rule.

The evaluation would look as follows:

```yaml
---
def:
  rule_schema:
    type: object
    properties:
      enabled:
        type: boolean
    required:
      - enabled
  eval:
    type: jq
    jq:
      - ingested:
          def: '.delete_branch_on_merge'
        profile:
          def: '.enabled'
```

The rule type above now allows us to compare the delete_branch_on_merge setting
we got from the GitHub call, and evaluate it against the enabled setting we've
registered for our rule type.

### Alerting

We'll now describe how you may get a notification if your entity doesn't
adhere to the rule. 

#### Security Advisory
When a repository is not adhering to the rule, you may want to create a security
advisory in the repository.

This is as simple as adding the following to the manifest:

```yaml
---
def:
  alert:
    type: security_advisory
    security_advisory:
      severity: 'low'
```

This will create a security advisory in your GitHub repository that you'll be
able to browse for information. Minder knows already what information to fill-in
to make the alert relevant.

#### Pull Request Comment
When a pull request is not adhering to the rule, you may want to add a comment to
the pull request.

This is as simple as adding the following to the manifest:

```yaml
---
def:
  alert:
    type: pull_request_comment
    pull_request_comment:
      review_message: "This is a message from the PR review alert type"
```

This will create a comment on your GitHub pull request using the provided review message.

`pull_request_comment` also works as a remediation, with or without
`line_comments`: set `remediate.type` to `pull_request_comment` and put the same
settings under `remediate.pull_request_comment`.

You can also use the output of the evaluation to create a custom message. For
example, you can use the following:

```yaml
def:
  alert:
    type: pull_request_comment
    pull_request_comment:
      review_message: |
        {{- range .EvalResultOutput }}  
        - {{ .msg }}
        {{- end }}
```

This will create a comment on your GitHub pull request listing each of the evaluation 
failure messages.

`.EvalResultOutput` comes from the Rego evaluation:

- If the policy defines a rule named `output`, its value is used. This lets you
  control exactly what the template receives.
- Otherwise, a `constraints` policy uses its `violations`. With the default
  `violation_format: text`, each violation is a plain string, so use
  `{{ . }}` instead of `{{ .msg }}`. The example above needs
  `violation_format: json`, which makes each violation an object with a `msg`
  field.
- Otherwise, a `deny-by-default` policy uses its `message`.

For example, a `constraints` policy can provide the comment text through
`output`, independently of how its violations are formatted:

```rego
violations contains {"msg": msg} if {
  # ... conditions ...
  msg := "Please describe the change in the pull request body"
}

output contains {"msg": v.msg} if {
  some v in violations
}
```

##### Line comments and suggestions

A rule can also attach line comments to the review, each with an optional
suggested change that the pull request author can apply with one click. Add
`line_comments` and point `from_output` at a list in the rule's `output`:

```yaml
def:
  alert:
    type: pull_request_comment
    pull_request_comment:
      review_message: 'Found {{ len .EvalResultOutput.comments }} problem(s)'
      line_comments:
        from_output: comments
        format: minder
```

The `minder` format assumes that the referenced `from_output` field is a list of
objects with the following fields. Objects which are missing a required field
will be skipped and reported in a separate pull request comment:

| Field        | Required | Description                                                                  |
| ------------ | -------- | ---------------------------------------------------------------------------- |
| `file`       | Yes      | Path of the file, relative to the repository root.                           |
| `line`       | Yes      | First line to comment on, in the new version of the file.                    |
| `end_line`   | No       | Last line, to comment on a range of lines. Defaults to `line`.               |
| `message`    | Yes      | The comment, in Markdown. Mentions such as `@user` don't notify anyone.      |
| `suggestion` | No       | Text that replaces lines `line` to `end_line`. An empty string deletes them. |

For example:

```json
{
  "file": "go.mod",
  "line": 12,
  "message": "Use a version without known vulnerabilities",
  "suggestion": "require github.com/example/lib v1.2.3"
}
```

- GitHub only accepts line comments on lines in the pull request's diff, and
  rejects all of a review's line comments if any of them is on another line.
  Rules that use the `diff` ingester, like the example below, only report lines
  in the diff.
- Only the first 50 items in the list are used. An item whose `message` and
  `suggestion` together are longer than 1024 characters is skipped.
- If findings aren't added as line comments, because GitHub rejected them,
  because there are more than 50, or because items are invalid, Minder posts a
  separate pull request comment that describes them, with GitHub's error if
  there is one. The review itself is still posted.
- Line comments are added when Minder creates the review. If the rule still
  fails after later commits, Minder leaves the review as it is: neither its text
  nor its line comments are updated.

The following rule checks that new Go and YAML files start with an SPDX license
header, and suggests the header where it's missing. It uses the `diff` ingester,
which gives the rule the lines that the pull request adds:

```yaml
---
version: v1
release_phase: alpha
type: rule-type
name: pr_license_header
display_name: Add license headers to new files
short_failure_message: New files are missing the license header
severity:
  value: low
description: |
  Checks that files whose first line is added in a pull request start with
  an SPDX license header, and suggests the header where it's missing.
guidance: |
  Add the SPDX license header at the top of each new file. You can accept
  the suggested changes in the pull request review to add it.
def:
  in_entity: pull_request
  rule_schema:
    type: object
    properties:
      copyright:
        type: string
        description: The copyright holder, e.g. "The Minder Authors".
      license:
        type: string
        description: The SPDX license identifier.
        default: Apache-2.0
    required:
      - copyright
  ingest:
    type: diff
    diff:
      type: full
  eval:
    type: rego
    rego:
      type: constraints
      def: |
        package minder

        import rego.v1

        # Files that need the header, and how a comment starts in each.
        comment_prefixes := {".go": "//", ".yaml": "#", ".yml": "#"}

        license := object.get(input.profile, "license", "Apache-2.0")

        year := time.date(time.now_ns())[0]

        # Added first lines, in files that need the header, that aren't the header.
        missing_header contains [file.name, prefix, first_line] if {
          some file in input.ingested.files
          some ext, prefix in comment_prefixes
          endswith(file.name, ext)
          some line in file.patch_lines
          line.line_number == 1
          first_line := object.get(line, "content", "")
          not startswith(first_line, sprintf("%s SPDX-FileCopyrightText:", [prefix]))
        }

        violations contains {"msg": sprintf("%s has no license header", [name])} if {
          some [name, _, _] in missing_header
        }

        output := {"comments": [comment |
          some [name, prefix, first_line] in missing_header
          comment := {
            "file": name,
            "line": 1,
            "message": "Add the license header at the top of this file.",
            "suggestion": concat("\n", [
              sprintf("%s SPDX-FileCopyrightText: Copyright %d %s", [prefix, year, input.profile.copyright]),
              sprintf("%s SPDX-License-Identifier: %s", [prefix, license]),
              "",
              first_line,
            ]),
          }
        ]}
  alert:
    type: pull_request_comment
    pull_request_comment:
      review_message: |
        {{ len .EvalResultOutput.comments }} new file(s) don't start with the
        license header. Accept the suggestions below to add it.
      line_comments:
        from_output: comments
        format: minder
```

To use it, add it to a profile with your copyright holder:

```yaml
pull_request:
  - type: pr_license_header
    def:
      copyright: The Minder Authors
```

### Remediation

Minder has the ability to auto-fix issues that it finds in your supply chain,
let's add an automated fix to this rule! Similarly to ingestion, remediations
also have several flavors or types. For our case, a simple REST remediation
suffices.

Let's see how it would look:

```yaml
---
def:
  remediate:
    type: rest
    rest:
      method: PATCH
      endpoint: '/repos/{{.Entity.Owner}}/{{.Entity.Name}}'
      body: |
        { "delete_branch_on_merge": {{ .Profile.enabled }} }
```

This effectively would do a PATCH REST call to the GitHub API if it finds that
the rule is out of compliance. We're able to parametrize the call with whatever
we defined in the profile using golang templates (that's the
`{{ .Profile.enabled }}` section you see in the message's body).

The `body` of a `rest` ingest or remediation must render to valid JSON, and
template values are inserted as-is, without escaping. To insert a string, use
`toJson` without surrounding quotes, so quotes and backslashes in the value are
escaped correctly:

```yaml
body: |
  { "name": {{ toJson .Params.name }} }
```

The method, endpoint and body can also be built from the rule's evaluation
output (`.EvalResultOutput`). A rule that sometimes fails without anything to
fix (for example, when the setting is managed somewhere Minder shouldn't
change) can render an **empty method** to skip the remediation: no request is
sent, and the remediation is recorded as skipped rather than as an error. Give
the rule a `default output := {}` and read the method with `index`, since a
missing key is an error in these templates:

```yaml
method: '{{ with index .EvalResultOutput "method" }}{{ . }}{{ end }}'
```

### Description & guidance

There are a couple of sections that allow us to give information to rule type
users about the rule and what to do with it. These are the description and
guidance. The description is simply a textual representation of what the rule
type should do. Guidance is the text that will show up if the rule fails.
Guidance is relevant when automatic remediations are not enabled, and we want to
give folks instructions on what to do to fix the issue.

For our rule, they will look as follows:

```yaml
---
version: v1
type: rule-type
name: my_cool_new_rule
context:
  provider: github
description: |
  This rule verifies that branches are deleted automatically once a pull
  request merges.
guidance: |
  To manage whether branches should be automatically deleted for your repository
  you need to toggle the "Automatically delete head branches" setting in the
  general configuration of your repository.

  For more information, see the GitHub documentation on the topic: https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-the-automatic-deletion-of-branches
```

## Trying the rule out

The whole rule can be seen in the
[rules and profiles GitHub repository](https://github.com/mindersec/minder-rules-and-profiles).
In order to try it out, we'll use the minder CLI, which points to the [Minder
server hosted by your friends at Custcodian](https://custcodian.dev/hosted).

Before continuing, make sure you use our Quickstart to install the CLI and
enroll your GitHub repos.

Let's create the rule:

```bash
minder ruletype create -f rules/github/automatic_branch_deletion.yaml
```

Here, you can already see how the description gets displayed. This same
description will be handy when browsing rules through `minder ruletype list`.

Let's now try it out! We can call our rule in a profile as follows:

```yaml
---
version: v1
type: profile
name: degustation-profile
context:
  provider: github
alert: 'on'
remediate: 'off'
repository:
  - type: automatic_branch_deletion
    def:
      enabled: true
```

We'll call this degustation-profile.yaml. Let's create it!

```bash
minder profile create -f degustation-profile.yaml
```

Now, let's view the status of the profile:

```bash
minder profile status list -n degustation-profile -d
```

Depending on how your repository is set up, you may see a failure or a success.
If you see a failure, you can enable automated remediations and see how Minder
fixes the issue for you.

## Conclusion

We've now created a basic new rule for Minder. There are more ingestion types,
rule evaluation engines, and remediation types that we can use today, and there
will be more in the future! If you need support writing your own rule types,
feel free to reach out to the Minder team.
