---
title: minder ruletype delete
---
## minder ruletype delete

Delete a rule type

### Synopsis

The ruletype delete subcommand lets you delete rule types within Minder.

```
minder ruletype delete [flags]
```

### Options

```
  -a, --all[=true|false]    Warning: Deletes all rule types
  -h, --help[=true|false]   help for delete
  -i, --id string           ID of rule type to delete
  -n, --name string         Name of rule type to delete
  -y, --yes[=true|false]    Bypass yes/no prompt when deleting all rule types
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

* [minder ruletype](minder_ruletype.md)	 - Manage rule types

