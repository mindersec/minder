# Helm charts for Minder server

![Version: 0.1.0](https://img.shields.io/badge/Version-0.1.0-informational?style=for-the-badge)
![Type: application](https://img.shields.io/badge/Type-application-informational?style=for-the-badge)
![AppVersion: 2023-07-31](https://img.shields.io/badge/AppVersion-2023--07--31-informational?style=for-the-badge)

Deploy Minder on Kubernetes

[Custcodian](https://custcodian.dev/hosted) runs Minder on Kubernetes, using these helm charts. In order to use
these helm charts, you will need the following:

- Postgres running in your cluster. In particular, you need a `postgres` Service
  in the `postgres` Namespace. The [`k8s-dev-setup`](../k8s-dev-setup/)
  directory has a sample postgres for local development and testing purposes.
  Note that the Postgres in that setup is **NOT** durable.

- The following Kubernetes secrets:

  - `minder-github-secrets`: Needs to contain API credentials for a GitHub
    app. In particular, the following keys are required:
    - `client_id`: The GitHub client ID to be used by Minder
    - `client_secret`: The GitHub client secret to be used by Minder

  - `minder-identity-secrets`: Needs to contain the OAuth 2 client secret for Minder
    server when authenticating with Keycloak. In particular, the following keys are required:
    - `identity_client_secret`: The Keycloak client secret to be used by Minder server

- In addition, if you are using Minder images which require authentication,
  you will want to create a `docker-registry` type credential with the name
  `minder-pull-secret`

- In addition, if you are using a GitHub App for authorization, you will need:
    - `minder-github-app-secrets`: Needs to contain API credentials for a GitHub
      app. In particular, the following keys are required:
        - `client_id`: The GitHub client ID to be used by Minder
        - `client_secret`: The GitHub client secret to be used by Minder
        - `private_key`: The GitHub App's private key for minting JWTs

## Building and running

You can build a (local) helm chart with `make helm` at the top-level of the
Minder repository. You can then run it with:

```helm
helm install minder config/helm/minder-0.1.0.tgz
```

Note that the helm chart does not specify a namespace, so Minder will be
installed in the namespace specified by your current Kubernetes context.

## Running the reminder service (optional)

The chart can also run the [reminder service](../../cmd/reminder), which
periodically asks the Minder server to re-evaluate entities. It is off by
default. To enable it, set `reminderSettings.enabled` and choose an event
driver:

```yaml
reminderSettings:
  enabled: true
  events:
    driver: cloudevents-nats
    nats:
      url: nats://nats.nats:4222
```

Reminder runs as a separate process from the server, so it can only use the
`sql` or `cloudevents-nats` event drivers. The server's default `go-channel`
driver is in-process, and reminder's messages would never reach the server, so
the chart refuses to render with any other driver. Configure the server with the
same driver, for example through `extra_config`:

```yaml
extra_config: |
  events:
    driver: cloudevents-nats
    nats:
      url: nats://nats.nats:4222
```

The chart renders reminder's `reminder-config.yaml` from these values. Use
`reminderSettings.config` for other reminder settings (such as `recurrence`),
and `reminderSettings.extraEnv` for secrets, for example
`REMINDER_DATABASE_DBPASS`. The chart sets `metrics` and
`metric_server` itself, so change the port with `reminderSettings.metricPort`.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| aws.accountID | string | `"123456789012"` |  |
| aws.migrate | object, optional | `{"iamRole":"minder_migrate_role"}` | AWS IAM migration settings |
| aws.migrate.iamRole | string | `"minder_migrate_role"` | IAM role to use for the migration job |
| aws.server | object, optional | `{"iamRole":"minder_server_role"}` | AWS IAM server settings |
| aws.server.iamRole | string | `"minder_server_role"` | IAM role to use for the server |
| db.host | string | `"postgres.postgres"` | Database host to use |
| deploymentSettings.affinity | object, optional | `nil` | Allow configuring pod affinity settings |
| deploymentSettings.extraVolumeMounts | array, optional | `nil` | Additional volume mounts |
| deploymentSettings.extraVolumes | array, optional | `nil` | Additional volumes to mount |
| deploymentSettings.image | string | `"ko://github.com/mindersec/minder/cmd/server"` | Image to use for the main deployment |
| deploymentSettings.imagePullPolicy | string | `"IfNotPresent"` | Image pull policy to use for the main deployment |
| deploymentSettings.initContainers | array, optional | `nil` | Additional init containers to run |
| deploymentSettings.resources | object | `{"limits":{"cpu":4,"memory":"1.5Gi"},"requests":{"cpu":1,"memory":"1Gi"}}` | Resources to use for the main deployment |
| deploymentSettings.secrets.appSecretName | string | `"minder-github-secrets"` | Name of the secret containing the GitHub configuration |
| deploymentSettings.secrets.authSecretName | string | `"minder-auth-secrets"` | Name of the secret containing the auth configuration |
| deploymentSettings.secrets.githubAppSecretName | string | `"minder-github-app-secrets"` | Name of the secret containing the GitHub App configuration |
| deploymentSettings.secrets.identitySecretName | string | `"minder-identity-secrets"` | Name of the secret containing the identity configuration |
| deploymentSettings.sidecarContainers | array, optional | `nil` | Additional configuration for sidecar containers |
| deploymentSettings.strategy | object, optional | `{"rollingUpdate":{"maxSurge":2,"maxUnavailable":0},"type":"RollingUpdate"}` | Allow for configuring the deployment's strategy |
| deploymentSettings.strategy.rollingUpdate | object, optional | `{"maxSurge":2,"maxUnavailable":0}` | RollingUpdate strategy settings |
| deploymentSettings.strategy.rollingUpdate.maxSurge | int | `2` | Max surge pods during a rolling update |
| deploymentSettings.strategy.rollingUpdate.maxUnavailable | int | `0` | Max unavailable pods during a rolling update |
| deploymentSettings.strategy.type | string | `"RollingUpdate"` | Type of deployment strategy to use |
| deploymentSettings.terminationGracePeriodSeconds | int | `30` | Termination grace period for the main deployment |
| extra_config | string | `"# Add content here\n"` | Additional configuration yaml beyond what's in server-config.yaml.example |
| extra_config_migrate | string | `"# Add even more content here\n"` | Additional configuration yaml that's applied to the migration job |
| hostname | string | `"minder.example.com"` | Hostname to use for the ingress configuration |
| hpaSettings.maxReplicas | int | `1` | Maximum number of replicas for the HPA |
| hpaSettings.metrics | object | `{"cpu":{"targetAverageUtilization":60}}` | Metrics to use for the HPA |
| hpaSettings.minReplicas | int | `1` | Minimum number of replicas for the HPA |
| ingress.annotations | object, optional | `{}` | annotations to use for the ingress |
| ingress.enabled | bool | `true` | Whether to create Ingress objects or not |
| migrationSettings.extraVolumeMounts | array, optional | `nil` | Additional volume mounts |
| migrationSettings.extraVolumes | array, optional | `nil` | Additional volumes to mount |
| migrationSettings.image | string | `"ko://github.com/mindersec/minder/cmd/server"` | Image to use for the migration job |
| migrationSettings.imagePullPolicy | string | `"IfNotPresent"` | Image pull policy to use for the migration job |
| migrationSettings.resources | object | `{"limits":{"cpu":1,"memory":"300Mi"},"requests":{"cpu":"200m","memory":"200Mi"}}` | Resources to use for the migration job |
| migrationSettings.sidecarContainers | array, optional | `nil` | Additional configuration for sidecar containers |
| reminderSettings.config | object | `{}` | Extra reminder configuration merged over the generated file, for example `recurrence`. `metrics` and `metric_server` are set by the chart and can't be overridden. See config/reminder-config.yaml.example. |
| reminderSettings.enabled | bool | `false` | Whether to deploy the reminder service |
| reminderSettings.events.driver | string | `""` | Event driver, `sql` or `cloudevents-nats`. Must match the driver the server uses. Required when reminder is enabled. |
| reminderSettings.events.nats.prefix | string | `"minder"` | Prefix for the NATS subjects, which must match the server's |
| reminderSettings.events.nats.url | string | `""` | NATS URL, required when the driver is `cloudevents-nats` |
| reminderSettings.extraEnv | array, optional | `[]` | Additional environment variables, for example `REMINDER_DATABASE_DBPASS` from a Secret |
| reminderSettings.extraVolumeMounts | array, optional | `[]` | Additional volume mounts |
| reminderSettings.extraVolumes | array, optional | `[]` | Additional volumes to mount |
| reminderSettings.image | string | `"ko://github.com/mindersec/minder/cmd/reminder"` | Image to use for the reminder deployment |
| reminderSettings.imagePullPolicy | string | `"IfNotPresent"` | Image pull policy to use for the reminder deployment |
| reminderSettings.metricPort | int | `9091` | Port for the metrics endpoint, also used by the probes. Set this instead of `metric_server` in `config`. |
| reminderSettings.replicas | int | `1` | Number of reminder replicas. Keep this at 1. Extra replicas increase the reminder rate without adding capacity. |
| reminderSettings.resources | object | `{"limits":{"memory":"256Mi"},"requests":{"cpu":"100m","memory":"128Mi"}}` | Resources to use for the reminder deployment. If empty, the template falls back to the defaults shown here. |
| rotateProviderTokensJobSettings.extraEnv | list | `[]` |  |
| rotateProviderTokensJobSettings.extraVolumeMounts | list | `[]` |  |
| rotateProviderTokensJobSettings.extraVolumes | list | `[]` |  |
| rotateProviderTokensJobSettings.image | string | `"ko://github.com/mindersec/minder/cmd/server"` |  |
| rotateProviderTokensJobSettings.imagePullPolicy | string | `"IfNotPresent"` |  |
| rotateProviderTokensJobSettings.resources | object | `{}` |  |
| rotateProviderTokensJobSettings.restartPolicy | string | `"OnFailure"` |  |
| rotateProviderTokensJobSettings.schedule | string | `"0 2 * * *"` |  |
| rotateProviderTokensJobSettings.sidecarContainers | list | `[]` |  |
| routes.enabled | bool | `true` | Whether to create HTTPRoute or not |
| routes.name | string | `"minder"` | The name of the HTTPRoute to create |
| routes.parentRefs | object, required | `[]` | parentRefs to use for the routes |
| service.grpcPort | int | `8090` | Port for the gRPC API |
| service.httpPort | int | `8080` | Port for the HTTP API |
| service.metricPort | int | `9090` | Port for the metrics endpoint |
| serviceAccounts.migrate | string, optional | `""` | If non-empty, minder will use the named ServiceAccount resources rather than creating a ServiceAccount |
| serviceAccounts.reminder | string | `""` |  |
| serviceAccounts.rotateProviderTokensJob | string | `""` |  |
| serviceAccounts.server | string, optional | `""` | If non-empty, minder will use the named ServiceAccount resources rather than creating a ServiceAccount |
| serviceAccounts.sessionExpirationPurgeJob | string | `""` |  |
| sessionExpirationPurgeJobSettings.extraEnv | list | `[]` |  |
| sessionExpirationPurgeJobSettings.extraVolumeMounts | list | `[]` |  |
| sessionExpirationPurgeJobSettings.extraVolumes | list | `[]` |  |
| sessionExpirationPurgeJobSettings.image | string | `"ko://github.com/mindersec/minder/cmd/server"` |  |
| sessionExpirationPurgeJobSettings.imagePullPolicy | string | `"IfNotPresent"` |  |
| sessionExpirationPurgeJobSettings.resources | object | `{}` |  |
| sessionExpirationPurgeJobSettings.restartPolicy | string | `"OnFailure"` |  |
| sessionExpirationPurgeJobSettings.schedule | string | `"0 0 * * *"` |  |
| sessionExpirationPurgeJobSettings.sidecarContainers | list | `[]` |  |
| trusty.endpoint | string | `"https://api.trustypkg.dev"` | Stacklok Insight host to use |