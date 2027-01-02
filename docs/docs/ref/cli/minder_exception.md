---
title: minder exception
---
## minder exception

Manage accepted risks for security findings

### Synopsis

Manage time-bound exceptions for security findings in a Minder project.

```
minder exception [flags]
```

### Options

```
  -h, --help[=true|false]   help for exception
  -j, --project string      ID of the project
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

* [minder](minder.md)	 - Minder controls the hosted minder service
* [minder exception create](minder_exception_create.md)	 - Create or update an accepted risk exception
* [minder exception delete](minder_exception_delete.md)	 - Delete an accepted risk exception
* [minder exception list](minder_exception_list.md)	 - List active exceptions

