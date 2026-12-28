---
title: minder profile status list
---
## minder profile status list

List profile status

### Synopsis

The profile status list subcommand lets you list profile status within Minder.

```
minder profile status list [flags]
```

### Options

```
  -d, --detailed[=true|false]   Show rule evaluations alongside the overall profile status
      --emoji[=true|false]      Use emojis in the output (default true)
  -h, --help[=true|false]       help for list
  -n, --name string             Profile name to list status for
      --ruleName string         Filter evaluations by rule name (implies --detailed)
  -r, --ruleType string         Filter evaluations by rule type (implies --detailed)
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

* [minder profile status](minder_profile_status.md)	 - Manage profile status

