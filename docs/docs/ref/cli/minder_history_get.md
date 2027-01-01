---
title: minder history get
---
## minder history get

Get evaluation history details

### Synopsis

The history get subcommand lets you retrieve details for an evaluation history record within Minder.

```
minder history get [flags]
```

### Options

```
      --emoji[=true|false]   Use emojis in the output (default true)
  -h, --help[=true|false]    help for get
  -i, --id string            ID of the evaluation history record to get
```

### Options inherited from parent commands

```
      --config string                Config file (default is $PWD/config.yaml)
      --grpc-host string             Server host (default "api.custcodian.dev")
      --grpc-insecure[=true|false]   Allow establishing insecure connections
      --grpc-port int                Server port (default 443)
      --identity-client string       Identity server client ID (default "minder-cli")
      --identity-url string          Identity server issuer URL (default "https://auth.custcodian.dev")
  -o, --output string                Output format (one of json,yaml,table) (default "table")
  -j, --project string               ID of the project
  -v, --verbose[=true|false]         Output additional messages to STDERR
```

### SEE ALSO

* [minder history](minder_history.md)	 - View evaluation history

