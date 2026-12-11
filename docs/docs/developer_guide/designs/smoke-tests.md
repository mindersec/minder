# Minder smoke tests

- **Author** Akshat
- **Status** Draft
- **Related issue** [#6439](https://github.com/mindersec/minder/issues/6439)

The [existing smoke suite](https://github.com/mindersec/smoke-tests) runs Robot
Framework tests against a configured Minder server. Keep that runner and move
the first working checks into this repository so they can exercise the server
built from the same commit.

## First pull request

Move the login and project-list checks. Run them with a CLI config, an offline
token, and an expected project ID. Use a fresh CLI state directory for each run
so a cached login cannot satisfy the test. Verify the authenticated user with
`minder auth whoami` and check that the expected project appears in
`minder project list`. This covers authentication and project access without
requiring a GitHub App installation.

Start with a host-side runner against `make run-docker`. Minder publishes gRPC
on `localhost:8090` and Keycloak on `localhost:8081`. The client uses the public
Keycloak issuer, while the server reaches Keycloak over the Compose network. For
a deployed server such as `api.custcodian.dev`, supply its endpoints, TLS
settings, issuer, and credentials through the same inputs.

## Follow-up work

1. Document how to create the test project and obtain the offline token after
   logging in to the [local server](../../run_minder_server/run_the_server.md).
   Then automate provisioning the test identity and project for a fresh Compose
   instance. Use a bounded readiness check before starting the suite.
2. Move the provider checks once a dedicated GitHub App installation and test
   repository are available. Reuse an installation approved by an operator and
   keep tests that modify GitHub resources opt-in.
3. Run the portable subset from trusted release CI against an isolated install
   of the exact Helm chart being validated. Record the chart digest and smoke
   test results, and apply a release marker only after the checks pass.

The first milestone is to run the same checks against Compose and a deployed
test project by changing only the inputs. A wrong project ID should fail the
project check in either environment.
