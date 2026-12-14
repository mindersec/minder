---
title: minder project role list
---
## minder project role list

List roles on a project within the minder control plane

### Synopsis

The minder project role list command allows one to list roles
available on a particular project.

```
minder project role list [flags]
```

### Options

```
  -h, --help[=true|false]   help for list
  -o, --output string       Output format (one of json,yaml,table) (default "table")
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

* [minder project role](minder_project_role.md)	 - Manage roles within a minder control plane

