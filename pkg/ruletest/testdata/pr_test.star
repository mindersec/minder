# SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
# SPDX-License-Identifier: Apache-2.0

def test_pr_entity_pass():
    res = eval(
        rule = "pr_rule",
        entity = {
            "number": 42,
            "repoOwner": "test",
            "repoName": "repo",
            "baseCloneUrl": "https://github.com/test/repo.git",
            "targetCloneUrl": "https://github.com/test/repo.git",
        },
        mock_fs = {
            "pr_marker.txt": "present\n",
        },
    )
    assert.eq(res["status"], "pass")
    assert.eq(res["message"], "")

def test_pr_entity_fail():
    res = eval(
        rule = "pr_rule",
        entity = {
            "number": 1,
            "repoOwner": "test",
            "repoName": "repo",
        },
        mock_fs = {},
    )
    assert.eq(res["status"], "fail")
