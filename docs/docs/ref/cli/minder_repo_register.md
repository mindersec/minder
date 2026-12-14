---
title: minder repo register
---
## minder repo register

Register a repository

### Synopsis

The repo register subcommand is used to register a repo within Minder.

```
minder repo register [flags]
```

### Options

```
  -a, --all[=true|false]    Register all unregistered repositories
  -h, --help[=true|false]   help for register
  -n, --name strings        List of repository names to register, i.e owner/repo,owner/repo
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
  -p, --provider string              Name of the provider, i.e. github
  -v, --verbose[=true|false]         Output additional messages to STDERR
```

### SEE ALSO

* [minder repo](minder_repo.md)	 - Manage repositories within a Minder project

