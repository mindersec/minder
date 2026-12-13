# SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
# SPDX-License-Identifier: Apache-2.0

# Tests for the ingested= parameter, which allows rule types that use the deps
# ingester to be tested without cloning real git repositories.

def test_no_new_deps_passes():
    res = eval(
        rule = "pr_deps_rule",
        entity = {
            "number": 1,
            "repoOwner": "test",
            "repoName": "repo",
        },
        ingested = {
            "node_list": {
                "nodes": [],
            },
        },
    )
    assert.eq(res["status"], "pass")
    assert.eq(res["message"], "")

def test_new_dep_added_fails():
    res = eval(
        rule = "pr_deps_rule",
        entity = {
            "number": 2,
            "repoOwner": "test",
            "repoName": "repo",
        },
        ingested = {
            "node_list": {
                "nodes": [
                    {
                        "id": "pkg:npm/lodash@4.17.4",
                        "name": "lodash",
                        "version": "4.17.4",
                    },
                ],
            },
        },
    )
    assert.eq(res["status"], "fail")
