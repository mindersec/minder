---
title: minder exception create
---
## minder exception create

Create or update an accepted risk exception

### Synopsis

Create or update a time-bound accepted risk exception for a security finding.

With --expires-in, the mo unit counts calendar months and keeps the time of day. If the
target month is shorter, the exception expires on its last day, so 1mo from March 31 is April 30.

```
minder exception create [flags]
```

### Options

```
      --entity-id string     ID of the entity for which to accept the risk
      --entity-name string   Name of the entity to look up, e.g. mindersec/minder
      --entity-type string   Type of the entity to look up by name (e.g. repository, artifact, pull_request)
      --expires-at string    Exception expiry time in RFC3339 format (maximum 366 days from now)
      --expires-in string    Time until the exception expires (maximum 366 days), for example 3mo, 3d, 72h, or 30m (units: mo for calendar months, d, h, m, s)
  -h, --help[=true|false]    help for create
  -o, --output string        Output format (one of json,yaml,table) (default "table")
      --profile string       Name of the profile containing the rule
      --provider string      Name of the provider of the entity to look up by name, i.e. github
      --reason string        Optional reason for accepting the risk
      --rule string          Name of the rule for which to accept the risk
```

### Options inherited from parent commands

```
      --config string                Config file (default is $PWD/config.yaml)
      --grpc-host string             Server host (default "api.custcodian.dev")
      --grpc-insecure[=true|false]   Allow establishing insecure connections
      --grpc-port int                Server port (default 443)
      --identity-client string       Identity server client ID (default "minder-cli")
      --identity-url string          Identity server issuer URL (default "https://auth.custcodian.dev")
  -j, --project string               ID of the project
  -v, --verbose[=true|false]         Output additional messages to STDERR
```

### SEE ALSO

* [minder exception](minder_exception.md)	 - Manage accepted risks for security findings

