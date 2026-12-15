---
title: minder project create
---
## minder project create

Create a sub-project within a minder control plane

### Synopsis

The create command creates a sub-project within a minder control plane.

```
minder project create [flags]
```

### Options

```
  -h, --help[=true|false]   help for create
  -n, --name string         The name of the project to create
  -o, --output string       Output format (one of json,yaml,table) (default "table")
  -j, --project string      The project to create the sub-project within
```

### Options inherited from parent commands

```
      --config string                Config file (default is $PWD/config.yaml)
      --grpc-host string             Server host (default "api.custcodian.dev")
      --grpc-insecure[=true|false]   Allow establishing insecure connections
      --grpc-port int                Server port (default 443)
      --identity-client string       Identity server client ID (default "minder-cli")
      --identity-url string          Identity server issuer URL (default "https://auth.custcodian.dev")
  -v, --verbose[=true|false]         Output additional messages to STDERR
```

### SEE ALSO

* [minder project](minder_project.md)	 - Manage project within a minder control plane

