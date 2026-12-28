---
title: minder exception list
---
## minder exception list

List active exceptions

### Synopsis

List active accepted risk exceptions for a Minder project.

```
minder exception list [flags]
```

### Options

```
      --absolute-time[=true|false]   Display exact RFC3339 expiry timestamps in the table
  -h, --help[=true|false]            help for list
  -o, --output string                Output format (one of json,yaml,table) (default "table")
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

