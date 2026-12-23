---
title: minder profile apply
---
## minder profile apply

Create or update a profile

### Synopsis

The profile apply subcommand lets you create or update new profiles for a project within Minder.

```
minder profile apply [files] [flags]
```

### Options

```
  -f, --file stringArray    Path or HTTP(S) URL to the YAML defining the profile (or - for stdin). Can be specified multiple files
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

* [minder profile](minder_profile.md)	 - Manage profiles

