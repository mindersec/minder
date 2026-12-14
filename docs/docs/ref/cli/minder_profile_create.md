---
title: minder profile create
---
## minder profile create

Create a profile

### Synopsis

The profile create subcommand lets you create new profiles for a project within Minder.

```
minder profile create [flags]
```

### Options

```
      --enable-alerts[=true|false]         Explicitly enable alerts for this profile. Overrides the YAML file.
      --enable-remediations[=true|false]   Explicitly enable remediations for this profile. Overrides the YAML file.
  -f, --file string                        Path to the YAML defining the profile (or - for stdin)
  -h, --help[=true|false]                  help for create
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

