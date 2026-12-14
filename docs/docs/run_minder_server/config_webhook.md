---
title: Configuring a webhook
sidebar_position: 60
---

Minder allows a webhook to be configured on the repository provider to respond
to provider events. Currently, Minder only supports GitHub. The webhook allows
GitHub to notify Minder when certain events occur in your repositories. To
configure the webhook, Minder needs to be accessible from the internet. If you
are running the server locally, you can use a service like
[ngrok](https://ngrok.com/) to expose your local server to the internet.

Here are the steps to configure the webhook:

1. **Expose your local server:** If you are running the server locally, start
   ngrok or a similar service to expose your local server to the internet. Note
   down the URL provided by ngrok (it will look something like
   `https://<random-hash>.ngrok.io`). Make sure to expose the port that Minder
   is running on (by default, this is port `8080`).

2. **Update the Minder configuration:** Open your `server-config.yaml` file and
   update the `webhook-config` section with the ngrok URL Minder is running on.
   The `external_webhook_url` should point to the `/api/v1/webhook/github`
   endpoint on your Minder server, and the `external_ping_url` should point to
   the `/api/v1/health` endpoint. The `webhook_secret` should match the secret
   configured in the GitHub webhook (under `github.payload_secret`).

```yaml
webhook-config:
  external_webhook_url: 'https://<ngrok-url>/api/v1/webhook/github'
  external_ping_url: 'https://<ngrok-url>/api/v1/health'
  webhook_secret: 'your-password' # Should match the secret configured in the GitHub webhook (github.payload_secret)
```

After these steps, your Minder server should be ready to receive webhook events
from GitHub, and add webhooks to repositories.

In case you need to update the webhook secret, you can do so by putting the new
secret in `webhook-config.webhook_secret` and for the duration of the migration,
the old secret(s) in a file referenced by
`webhook-config.previous_webhook_secret_file`. The old webhook secrets will then
only be used to verify incoming webhooks messages, not for creating or updating
webhooks and can be removed after the migration is complete.

`previous_webhook_secret_file` splits secrets on whitespace, so it can't hold a
secret that contains spaces or newlines. For those, use
`webhook-config.previous_webhook_secret_base64_file` instead, with one
base64-encoded secret per line. To add a secret exactly as it is stored in
`webhook_secret_file`, run `base64 -w0 < secret-file >> previous-file` followed
by `echo >> previous-file`. Both files can be set.

In order to rotate webhook secrets, you can use the `minder-server` CLI tool to
update the webhook secret.

```bash
minder-server webhook update -p github
```

Note that the command simply replaces the webhook secret on the provider side.
You will still need to update the webhook secret in the server configuration to
match the provider's secret.

## Docker Hub push webhook secret

:::note

Docker Hub push webhooks are not handled yet. This setting is in place for
upcoming support, tracked in
[#7203](https://github.com/mindersec/minder/issues/7203).

:::

Docker Hub does not sign webhook deliveries or let you add custom headers, so
Minder authenticates Docker Hub webhooks with a token in the webhook URL
instead. The token is derived from a server-side secret and the provider's ID,
so each Docker Hub provider gets its own webhook URL.

Set the secret under `provider.dockerhub` in your `server-config.yaml`:

```yaml
provider:
  dockerhub:
    webhook_secret: 'a-random-secret-string'
    # Or read the secret from a file instead:
    # webhook_secret_file: /secrets/dockerhub_webhook_secret
```

The `dockerhub` section is optional. Without a webhook secret, Minder accepts no
Docker Hub webhook tokens.

To rotate the secret, put the new secret in `webhook_secret` (or
`webhook_secret_file`) and list the old secret(s) in a file referenced by
`previous_webhook_secret_file` (or `previous_webhook_secret_base64_file`), as
for the GitHub webhook secret above. Tokens derived from a previous secret are
still accepted, so existing Docker Hub webhooks keep working until their URLs
are updated. Remove the old secrets once every webhook uses a URL derived from
the new secret. Previous secrets are read when Minder starts, so restart Minder
after changing the file.
