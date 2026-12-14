---
title: minder ruletype apply
---
## minder ruletype apply

Apply a rule type

### Synopsis

The ruletype apply subcommand lets you create or update rule types for a project within Minder.

```
minder ruletype apply [files...] [flags]
```

### Options

```
  -f, --file stringArray    Path or HTTP(S) URL to the YAML defining the rule type (or - for stdin). Can be specified multiple times. Can be a directory.
  -h, --help[=true|false]   help for apply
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

