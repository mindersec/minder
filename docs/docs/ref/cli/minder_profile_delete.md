---
title: minder profile delete
---
## minder profile delete

Delete a profile

### Synopsis

The profile delete subcommand lets you delete profiles within Minder.

```
minder profile delete [flags]
```

### Options

```
  -h, --help[=true|false]   help for delete
  -i, --id string           ID of profile to delete
  -n, --name string         Name of profile to delete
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

