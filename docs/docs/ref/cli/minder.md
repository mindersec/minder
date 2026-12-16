---
title: minder
---
## minder

Minder controls the hosted minder service

### Synopsis

For more information about minder, please visit:
https://docs.mindersec.dev/

### Options

```
      --config string                Config file (default is $PWD/config.yaml)
      --grpc-host string             Server host (default "api.custcodian.dev")
      --grpc-insecure[=true|false]   Allow establishing insecure connections
      --grpc-port int                Server port (default 443)
  -h, --help[=true|false]            help for minder
      --identity-client string       Identity server client ID (default "minder-cli")
      --identity-url string          Identity server issuer URL (default "https://auth.custcodian.dev")
  -v, --verbose[=true|false]         Output additional messages to STDERR
```

### SEE ALSO

* [minder apply](minder_apply.md)	 - Apply multiple minder resources
* [minder artifact](minder_artifact.md)	 - Manage artifacts within a minder control plane
* [minder auth](minder_auth.md)	 - Authorize and manage accounts within a minder control plane
* [minder completion](minder_completion.md)	 - Generate the autocompletion script for the specified shell
* [minder datasource](minder_datasource.md)	 - Manage data sources within a minder control plane
* [minder entity](minder_entity.md)	 - Manage entities within a Minder project
* [minder exception](minder_exception.md)	 - Manage accepted risks for security findings
* [minder history](minder_history.md)	 - View evaluation history
* [minder profile](minder_profile.md)	 - Manage profiles
* [minder project](minder_project.md)	 - Manage project within a minder control plane
* [minder provider](minder_provider.md)	 - Manage providers within a minder control plane
* [minder repo](minder_repo.md)	 - Manage repositories within a Minder project
* [minder ruletype](minder_ruletype.md)	 - Manage rule types
* [minder set-project](minder_set-project.md)	 - Move the current context to another project
* [minder version](minder_version.md)	 - Print minder CLI version

