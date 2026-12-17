---
title: minder apply
---
## minder apply

Apply multiple minder resources

### Synopsis

The apply subcommand lets you apply multiple Minder resources at once.

```
minder apply [flags]
```

### Options

```
  -f, --file strings        Input file, directory, or HTTP(S) URL
      --git strings         Remote git repository URL (e.g. https://github.com/org/repo?subdir)
  -h, --help[=true|false]   help for apply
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

