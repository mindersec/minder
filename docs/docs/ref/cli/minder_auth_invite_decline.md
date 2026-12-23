---
title: minder auth invite decline
---
## minder auth invite decline

Declines a pending invitation

### Synopsis

Declines a pending invitation for the current minder user

```
minder auth invite decline [flags]
```

### Options

```
  -h, --help[=true|false]   help for decline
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

* [minder auth invite](minder_auth_invite.md)	 - Manage user invitations

