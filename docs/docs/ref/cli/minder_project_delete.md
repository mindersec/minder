---
title: minder project delete
---
## minder project delete

Delete a sub-project within a minder control plane

### Synopsis

Delete a sub-project within a minder control plane

```
minder project delete [flags]
```

### Options

```
  -h, --help[=true|false]   help for delete
  -j, --project string      The sub-project to delete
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

