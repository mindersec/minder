
# Contributing to Minder
First off, thank you for taking the time to contribute to Minder! :+1: :tada: Minder is released under the Apache 2.0 license. If you would like to contribute to Minder or just want to hack on the code, this document should help you get started. You can find some hints for starting development in Minder's [README](https://github.com/mindersec/minder/blob/main/README.md).

## Table of contents
- [Code of Conduct](#code-of-conduct)
- [Community Meetings](#community-meetings)
- [Reporting Security Vulnerabilities](#reporting-security-vulnerabilities)
- [How to Contribute](#how-to-contribute)
  - [Using GitHub Issues](#using-github-issues)
  - [Sign the Contributor License Agreement](#sign-the-contributor-license-agreement)
  - [Not sure how to start contributing...](#not-sure-how-to-start-contributing)
  - [Pull Request Process](#pull-request-process)
  - [Running Tests](#running-tests)
  - [Contributing to docs](#contributing-to-docs)
  - [CLI Conventions](#cli-conventions)
  - [Commit Message Guidelines](#commit-message-guidelines)

## Code of Conduct
This project and all members must abide by the [OpenSSF Code of Conduct](https://openssf.org/community/code-of-conduct/).

## Community Meetings

* Minder holds regular community meetings. The schedule is available on the [OpenSSF Community Calendar](https://calendar.google.com/calendar/embed?src=s63voefhp5i9pfltb555404s4s%40group.calendar.google.com).
* We encourage everyone to join — it's a great way to get involved, ask questions, and follow the project's direction.
* The project charter and governance documents can be found in the [mindersec/community](https://github.com/mindersec/community) repository.

## Reporting Security Vulnerabilities

If you think you have found a security vulnerability in Minder, please DO NOT disclose it publicly until we’ve had a chance to fix it. Please don’t report security vulnerabilities using GitHub issues; instead, please follow this [process](https://github.com/mindersec/minder/blob/main/SECURITY.md).

## How to Contribute

### Using GitHub Issues
We use GitHub issues to track bugs and enhancements. If you have a general usage question, please ask in the OpenSSF Slack [#minder](https://openssf.slack.com/archives/C07SP9RSM2L) channel.

If you are reporting a bug, please help to speed up problem diagnosis by providing as much information as possible. Ideally, that would include a small sample project that reproduces the problem.

### Sign the Contributor License Agreement
Before we accept a non-trivial patch or pull request, we will need you to sign the [Contributor License Agreement](https://cla-assistant.io/mindersec/minder). Signing the contributor’s agreement does not grant anyone commit rights to the main repository, but it does mean that we can accept your contributions, and you will get an author credit if we do. Active contributors might be asked to join the core team and given the ability to merge pull requests.

### Not sure how to start contributing...
PRs to resolve existing issues are greatly appreciated, and issues labeled as ["good first issue"](https://github.com/mindersec/minder/issues?q=is%3Aopen+is%3Aissue+label%3A%22good+first+issue%22) are a great place to start!

### Pull Request Process
* Create an issue outlining the fix or feature.
* Fork the Minder repository to your own GitHub account and clone it locally.
* Hack on your changes.
* Correctly format your commit messages, see [Commit Message Guidelines](#Commit-Message-Guidelines) below.
* Open a PR by ensuring the title and its description reflect the content of the PR.
* Ensure that CI passes, if it fails, fix the failures.
* Every pull request requires a review from the core Minder team before merging.
* Once approved, all of your commits will be squashed into a single commit with your PR title.

### Running Tests

Before running the full test suite, install the required tools:

```bash
make bootstrap
```

Then generate the example rules and profiles used by some tests:

```bash
make init-examples
```

Run the linter to check your changes:

```bash
make lint
```

Run the tests:

```bash
go test ./...
```

### Contributing to docs
Follow [this guide](https://github.com/mindersec/minder/blob/main/docs/README.md) for instructions on building, running, and previewing Minder's documentation.

### CLI Conventions
When implementing or updating CLI commands, follow the [CLI Output Stream Conventions](docs/docs/developer_guide/cli_streams.md) to ensure consistent routing of command payloads to `stdout` and diagnostic messages, prompts, warnings, and errors to `stderr`.

### Commit Message Guidelines
We follow the commit formatting recommendations found on [Chris Beams' How to Write a Git Commit Message article](https://chris.beams.io/posts/git-commit/):

1. Separate the subject from the body with a blank line
1. Limit the subject line to 50 characters
1. Capitalize the subject line
1. Do not end the subject line with a period
1. Use the imperative mood in the subject line
1. Use the body to explain what and why vs. how
