# SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
# SPDX-License-Identifier: Apache-2.0

def test_pr_license_header_missing_headers():
    files_payload = json.encode([
        {"filename": "cmd/new.go", "patch": "@@ -0,0 +1,2 @@\n+package main\n+"},
        {"filename": "cmd/ok.go", "patch": "@@ -0,0 +1 @@\n+// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors"},
        {"filename": "deploy/new.yaml", "patch": "@@ -0,0 +1 @@\n+---"},
        {"filename": "cmd/edited.go", "patch": "@@ -39,0 +40,1 @@\n+return nil"},
        {"filename": "README.md", "patch": "@@ -0,0 +1 @@\n+# Minder"},
        {"filename": "cmd/deleted.go", "status": "removed"},
    ])

    res = eval(
        rule="pr_license_header",
        entity={
            "repo_owner": "owner",
            "repo_name": "repo",
            "number": 7,
            "commit_sha": "abc123",
        },
        profile={"copyright": "The Minder Authors"},
        alert="on",
        mock_http={
            "GET /repos/owner/repo/pulls/7/files": body(files_payload),
            "GET /repos/owner/repo/pulls/7/reviews": body("[]"),
            "POST /repos/owner/repo/pulls/7/reviews": body(
                '{"id":1,"html_url":"https://github.com/owner/repo/pull/7#pullrequestreview-1"}'
            ).code(201),
        },
    )

    assert.eq(res["status"], "fail")
    assert.eq(res["alert"]["mode"], "on")
    assert.eq(res["alert"]["status"], "on")
    assert.eq(res["alert"]["metadata"]["review_id"], "1")
    assert.eq(
        res["alert"]["metadata"]["pull_request_url"],
        "https://github.com/owner/repo/pull/7#pullrequestreview-1",
    )
    assert.true(res["alert"]["metadata"]["submitted_at"] != "")

    assert.eq(len(res["requests"]), 3)
    post_reqs = [
        req for req in res["requests"]
        if req["method"] == "POST" and req["path"] == "/repos/owner/repo/pulls/7/reviews"
    ]
    assert.eq(len(post_reqs), 1)

    review = json.decode(post_reqs[0]["body"])
    assert.eq(review["commit_id"], "abc123")
    assert.eq(review["event"], "COMMENT")
    assert.eq(
        review["body"],
        "2 new file(s) don't start with the\nlicense header. Accept the suggestions below to add it.\n\n\n<!-- minder-rule: pr_license_header -->",
    )

    comments = review["comments"]
    assert.eq(len(comments), 2)

    by_path = {}
    for c in comments:
        by_path[c["path"]] = c
    assert.eq(len(by_path), 2)
    assert.true("cmd/new.go" in by_path)
    assert.true("deploy/new.yaml" in by_path)

    go_comment = by_path["cmd/new.go"]
    yaml_comment = by_path["deploy/new.yaml"]
    assert.eq(go_comment["line"], 1)
    assert.eq(go_comment["side"], "RIGHT")

    assert.eq(yaml_comment["line"], 1)
    assert.eq(yaml_comment["side"], "RIGHT")

    # Rego computes the current year dynamically via time.now_ns().
    year = go_comment["body"].split("Copyright ")[1].split(" ")[0]
    assert.eq(len(year), 4)
    assert.true(year.isdigit())

    message = "Add the license header at the top of this file."
    assert.eq(
        go_comment["body"],
        message + "\n\n```suggestion\n// SPDX-FileCopyrightText: Copyright " + year + " The Minder Authors\n// SPDX-License-Identifier: Apache-2.0\n\npackage main\n```",
    )
    assert.eq(
        yaml_comment["body"],
        message + "\n\n```suggestion\n# SPDX-FileCopyrightText: Copyright " + year + " The Minder Authors\n# SPDX-License-Identifier: Apache-2.0\n\n---\n```",
    )

def test_pr_license_header_passing():
    res = eval(
        rule="pr_license_header",
        entity={
            "repo_owner": "owner",
            "repo_name": "repo",
            "number": 7,
            "commit_sha": "abc123",
        },
        profile={"copyright": "The Minder Authors"},
        mock_http={
            "GET /repos/owner/repo/pulls/7/files": body(
                '[{"filename":"cmd/ok.go","patch":"@@ -0,0 +1 @@\\n+// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors"}]'
            ),
        },
    )

    assert.eq(res["status"], "pass")

def test_pr_license_header_alert_error():
    res = eval(
        rule="pr_license_header",
        entity={
            "repo_owner": "owner",
            "repo_name": "repo",
            "number": 7,
            "commit_sha": "abc123",
        },
        profile={"copyright": "The Minder Authors"},
        alert="on",
        mock_http={
            "GET /repos/owner/repo/pulls/7/files": body(
                '[{"filename":"cmd/new.go","patch":"@@ -0,0 +1 @@\\n+package main"}]'
            ),
            "GET /repos/owner/repo/pulls/7/reviews": body("[]"),
            "POST /repos/owner/repo/pulls/7/reviews": body('{"message":"boom"}').code(500),
        },
    )

    assert.eq(res["status"], "fail")
    assert.eq(res["alert"]["mode"], "on")
    assert.eq(res["alert"]["status"], "error")
    assert.eq(res["alert"]["metadata"], None)
    assert.true("error creating PR review" in res["alert"]["message"])
    assert.eq(len(res["requests"]), 3)
    assert.eq(res["requests"][2]["method"], "POST")
    assert.eq(res["requests"][2]["path"], "/repos/owner/repo/pulls/7/reviews")
