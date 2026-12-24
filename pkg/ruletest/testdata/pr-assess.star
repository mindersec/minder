# SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
# SPDX-License-Identifier: Apache-2.0

def test_pr_without_dependency_changes():
    res = eval(
        rule="pr_vulnerability_check",
        entity={"repo_owner": "test", "repo_name": "repo", "number": 1},
        mock_http={
            "/repos/test/repo/pulls/1/files": body('[{"filename": "README.md", "status": "modified"}]'),
        },
    )
    assert.eq(res["status"], "pass")

def test_pr_list_files_error():
    res = eval(
        rule="pr_vulnerability_check",
        entity={"repo_owner": "test", "repo_name": "repo", "number": 1},
        mock_http={
            "/repos/test/repo/pulls/1/files": body('{"message": "Not Found"}').code(404),
        },
    )
    assert.eq(res["status"], "error")

# GitHub leaves out "patch" when a file's diff is too large. The rule can't see
# the added dependencies then, so it must not pass.
def test_pr_lockfile_diff_too_large():
    res = eval(
        rule="pr_vulnerability_check",
        entity={"repo_owner": "test", "repo_name": "repo", "number": 1},
        mock_http={
            "/repos/test/repo/pulls/1/files": body('[{"filename": "package-lock.json", "status": "modified", "additions": 5091, "deletions": 4878, "changes": 9969}]'),
        },
    )
    assert.eq(res["status"], "error")
    assert.true("package-lock.json" in res["message"])

def test_pr_large_lockfile_deleted():
    res = eval(
        rule="pr_vulnerability_check",
        entity={"repo_owner": "test", "repo_name": "repo", "number": 1},
        mock_http={
            "/repos/test/repo/pulls/1/files": body('[{"filename": "package-lock.json", "status": "removed", "additions": 0, "deletions": 9969, "changes": 9969}]'),
        },
    )
    assert.eq(res["status"], "pass")
