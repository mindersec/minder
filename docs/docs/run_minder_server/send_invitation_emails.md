---
title: Sending invitation emails
sidebar_position: 68
---

When you [invite someone to a project](../user_management/adding_users.md) with
`minder project role grant --email`, Minder can email them the invitation.
Minder sends these emails through an SMTP relay. If no relay is configured,
Minder doesn't send them; invitees can still accept with the code or link shown
to the person who invited them.

To change what the emails look like, see
[Customizing Email Templates](customize_email_templates.md).

## Configure SMTP

Add an `smtp` block under `email` in your server configuration:

```yaml
email:
  minder_url_base: 'https://minder.example.com'
  smtp:
    sender: 'noreply@example.com'
    host: 'smtp.example.com'
    port: 587
    username: 'smtp-user'
    password_file: '/secrets/smtp-password'
```

- `sender` and `host` are required. Minder only sends email when both are set.
- Set `port` explicitly: without it Minder connects on port 25. Most relays,
  including SES and SendGrid, expect 587. Minder requires TLS and uses STARTTLS.
- `username` and `password_file` are optional. Leave them out if your relay
  doesn't need authentication. `password_file` should point at a file, for
  example a mounted Kubernetes secret, so the password isn't stored in the
  configuration itself. Minder checks at startup that the file exists and is
  readable, and reads it again each time it sends an email, so you can rotate
  the password without restarting.

Each setting can also be set with an environment variable, for example
`MINDER_EMAIL_SMTP_HOST` or `MINDER_EMAIL_SMTP_PASSWORD_FILE`.

## Migrating from AWS SES or SendGrid

Earlier versions of Minder could send email directly through the AWS SES and
SendGrid APIs. Both services accept SMTP, so Minder now only supports SMTP.

If your configuration still has an `email.aws_ses` or `email.sendgrid` block and
no `email.smtp` block, the server won't start, and the error says which settings
to use instead. If `email.smtp` is also configured, Minder logs a warning and
uses SMTP. Remove the old block once you've switched.

### SendGrid

SendGrid's SMTP relay uses the literal username `apikey` and your API key as the
password, so you can reuse the file you had in `api_key_file`:

```yaml
email:
  smtp:
    sender: 'noreply@example.com'
    host: 'smtp.sendgrid.net'
    port: 587
    username: 'apikey'
    password_file: '/secrets/sendgrid-api-key'
```

### AWS SES

```yaml
email:
  smtp:
    sender: 'noreply@example.com' # still has to be a verified SES identity
    host: 'email-smtp.us-east-1.amazonaws.com' # use your SES region
    port: 587
    username: 'AKIAEXAMPLE' # SES SMTP username
    password_file: '/secrets/ses-smtp-password'
```

SES over SMTP needs **SES SMTP credentials**, which you create in the SES
console under **SMTP settings**. They belong to an IAM user: the username is
that user's access key ID, and the password is derived from its secret access
key, so you can't use the secret access key itself as the password.

This is a change from the old SES integration, which used the AWS default
credential chain (for example an instance profile or an IAM role for the
Kubernetes service account), so it needed no stored secret. With SMTP you have
to store the SMTP password and make it available to Minder through
`password_file`. For details, see
[Obtaining Amazon SES SMTP credentials](https://docs.aws.amazon.com/ses/latest/dg/smtp-credentials.html).
