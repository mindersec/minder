-- SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
-- SPDX-License-Identifier: Apache-2.0

BEGIN;

-- Bundle subscriptions are no longer supported: the marketplace that created
-- them has been removed and nothing can update or delete the bundled profiles,
-- rule types and data sources anymore while they keep a non-NULL
-- subscription_id. Clear the association so that these rows are treated as
-- ordinary project resources.

UPDATE data_sources SET subscription_id = NULL WHERE subscription_id IS NOT NULL;

UPDATE profiles SET subscription_id = NULL WHERE subscription_id IS NOT NULL;

UPDATE rule_type SET subscription_id = NULL WHERE subscription_id IS NOT NULL;

COMMIT;
