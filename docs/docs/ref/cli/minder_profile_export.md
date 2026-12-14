---
title: minder profile export
---
## minder profile export

Export profile and associated resources

### Synopsis

The profile export subcommand lets you retrieve the definition of a profile and its associated resources.

```
minder profile export [flags]
```

### Options

```
  -h, --help[=true|false]   help for export
  -i, --id string           ID for the profile to query
  -n, --name string         Name for the profile to query
  -o, --output string       Output file (or stdout) (default "-")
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

* [minder profile](minder_profile.md)	 - Manage profiles

