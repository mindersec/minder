---
title: Enabling private repositories
sidebar_position: 65
---

By default, Minder allows public repositories to be registered. To let a project
use private repositories, grant the `private_repositories_enabled` entitlement
to that project.

Without the entitlement, Minder hides private repositories during registration
and rejects attempts to register them through the API. Granting the entitlement
doesn't change the provider's permissions. The provider must already have access
to the repositories you want to register.

## Grant access to an existing project

As a server administrator, you can grant the entitlement directly in the Minder
database. Sub-projects don't inherit the entitlement, so repeat these steps for
each project that needs access.

1. Find the project's ID with `minder project list`.
1. Connect to the Minder database with `psql` and replace `PROJECT_ID` with that
   ID in the following statement.

   ```sql
   INSERT INTO entitlements (feature, project_id)
   VALUES ('private_repositories_enabled', 'PROJECT_ID')
   ON CONFLICT DO NOTHING;
   ```

Run `minder repo register` in the same project to see the private repositories
available for registration. You don't need to restart the server.

To revoke the entitlement, replace `PROJECT_ID` with the same project ID and run
the following statement.

```sql
DELETE FROM entitlements
WHERE feature = 'private_repositories_enabled' AND project_id = 'PROJECT_ID';
```

## Tell users where to request access

When Minder filters out private repositories, `minder repo register` reports how
many it omitted and why, even when public repositories are available. The count
only includes repositories the provider returned. If Minder filters out none,
the CLI skips the message.

To direct users to an access request form or instructions, set
`features.private_repositories_info_url` in your server configuration.

```yaml
features:
  private_repositories_info_url: 'https://example.org/request-access'
```

The URL is empty by default. In that case, the CLI asks users to contact their
Minder server administrator. Setting the URL changes the message without
granting access.

## Automatically grant access to new projects

If you provision many projects, Minder can grant the entitlement when it creates
a project. Minder reads the creator's roles from the `realm_access.roles` claim
in their JWT. Your identity provider must supply this claim.

Map a role to the entitlement in your server configuration. If you also set
`private_repositories_info_url`, put both settings under the same `features`
key.

```yaml
features:
  membership_feature_mapping:
    private-repos: private_repositories_enabled
```

With this mapping, Minder grants the entitlement to each project created by a
user with the `private-repos` role. This includes the user's initial project and
any new sub-projects. Changing the mapping doesn't affect existing projects.

:::note

Use lowercase role names. [Viper](https://github.com/spf13/viper) lowercases
configuration keys, so a role named `Private-Repos` won't match.

:::
