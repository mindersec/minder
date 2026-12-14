---
title: Enabling private repositories
sidebar_position: 65
---

By default, Minder only works with public repositories. To let a project use
private repositories, you turn on the `private_repositories_enabled` feature for
that project. Minder calls a per-project feature like this an _entitlement_.

This page is for people who run their own Minder server. It shows what happens
without the entitlement, and the two ways to turn it on.

## What happens without it

If a project doesn't have the entitlement:

- `minder repo register` doesn't list private repositories. If all of your
  remaining repositories are private, you only see `No repos left to register`.
- Registering a private repository any other way, for example through the API,
  fails with `private repositories are not allowed in this project`.
- Minder skips webhook events from private repositories in that project, so
  they aren't evaluated.

The only other sign is a `filtering out private repositories` line in the server
log.

## Turn it on for new projects

Minder can turn the entitlement on by itself when it creates a project, based on
the Keycloak realm roles of the person who creates it. To do this, map a role to
the feature in your server configuration:

```yaml
features:
  membership_feature_mapping:
    private-repos: private_repositories_enabled
```

With this setting, every project created by someone with the `private-repos`
role gets private repository support. That includes the project Minder creates
the first time someone signs in, and any sub-projects they create later. Minder
reads the roles from the `realm_access.roles` claim in the user's token.

:::note

Use lowercase role names. Minder reads its configuration with
[Viper](https://github.com/spf13/viper), which lowercases map keys, so a role
named `Private-Repos` never matches.

:::

The mapping only applies when a project is created. Changing it later doesn't
affect projects that already exist.

## Turn it on for an existing project

Minder doesn't have a command for this on purpose. Whether a project can use
private repositories is your decision as the server operator, and you might want
to connect it to your own billing or account system.

Minder stores entitlements in the `entitlements` table of its database, one row
for each project and feature. On a local development server, for example:

1. Find the project's ID with `minder project list`.
1. Add the row with `psql`, replacing `PROJECT_ID` with that ID:

   ```sql
   INSERT INTO entitlements (feature, project_id)
   VALUES ('private_repositories_enabled', 'PROJECT_ID')
   ON CONFLICT DO NOTHING;
   ```

The change works right away, without a restart, because Minder checks the
database each time. Sub-projects don't inherit the entitlement, so add a row for
each project that needs it. To turn it off again, delete the row.
