---
title: minder exception delete
---
## minder exception delete

Delete an accepted risk exception

### Synopsis

Delete an accepted risk exception by its UUID. Use minder exception list -o json to find exception IDs.
To delete an active exception by name, identify the entity by name, type, and provider, and specify its profile and rule.
Profile and rule names are matched case-insensitively.

```
minder exception delete [flags]
```

### Examples

```
  minder exception delete --entity-type repository --provider github \
    --entity-name mindersec/minder --profile security --rule dependency-vulnerability
```

### Options

```
      --entity-name string   Name of the entity to look up, e.g. mindersec/minder
      --entity-type string   Type of the entity to look up by name (e.g. repository, artifact, pull_request)
  -h, --help[=true|false]    help for delete
  -i, --id string            UUID of the exception to delete
      --profile string       Name of the profile containing the rule
      --provider string      Name of the provider of the entity to look up by name, i.e. github
      --rule string          Name of the rule covered by the exception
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

