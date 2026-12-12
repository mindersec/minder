# SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
# SPDX-License-Identifier: Apache-2.0

# Demonstrates matching mock_http requests on method, headers, and body.
#
# The branch_protection_reviews rule does a GET to
# /repos/test/repo/branches/main/protection with no request body and no custom
# headers, so the mocks below use the new method(), header(), and match_body()
# matchers to select which response to return.

def test_match_method_get():
    # The rule does a GET; the mock only matches GET requests.
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": body('{"required_pull_request_reviews": {"required_approving_review_count": 2}}')
                .method("GET")
        }
    )
    assert.eq(res["status"], "pass")

def test_match_method_post_mismatch():
    # Requiring POST when the rule does a GET means no mock matches -> error.
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": body('{}')
                .method("POST")
        }
    )
    assert.eq(res["status"], "error")

def test_match_body_mismatch():
    # A GET request has an empty body, so requiring a non-empty body -> error.
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": body('{}')
                .method("GET")
                .match_body('{"query": "..."}')
        }
    )
    assert.eq(res["status"], "error")

def test_match_header_mismatch():
    # The rule sends no custom headers, so requiring one -> error.
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": body('{}')
                .method("GET")
                .header("X-Custom", "value")
        }
    )
    assert.eq(res["status"], "error")

# A GraphQL-style API often serves several POSTs to the same URL, distinguished
# only by the request body. A list of mocks for one URL expresses this: the
# first mock whose criteria match wins.
def test_match_multiple_bodies_same_url():
    # Both mocks are for the same URL. The first matches the rule's GET (no
    # body matcher required), so it is served and the second is never tried.
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": [
                body('{"required_pull_request_reviews": {"required_approving_review_count": 2}}')
                    .method("GET"),
                body('{}').method("POST"),
            ]
        }
    )
    assert.eq(res["status"], "pass")
