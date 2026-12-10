# SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
# SPDX-License-Identifier: Apache-2.0

def test_eval_success():
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": body('{"required_pull_request_reviews": {"required_approving_review_count": 2}}')
        }
    )
    assert.eq(res["status"], "pass")

def test_eval_fail():
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": body('{"required_pull_request_reviews": {"required_approving_review_count": 1}}')
        }
    )
    assert.eq(res["status"], "fail")
    assert.eq(res["message"], "evaluation failure: denied")
    assert.eq(res["details"], "denied for test/repo")

def test_eval_error_404():
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "/repos/test/repo/branches/main/protection": body('{"message": "Not found"}').code(404)
        }
    )
    # The rule has no fallback for 404, so the error body isn't evaluated as data:
    # ingestion fails, as it does with a real provider.
    assert.eq(res["status"], "error")
    assert.true("404" in res["message"])
    assert.eq(res["details"], "")

# A mock_http key that is not a valid ServeMux pattern, or two keys that
# collide once the scheme and query string are stripped, must fail the
# eval() call with an error rather than panicking the whole run.
def test_fail_mock_http_colliding_keys():
    eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "https://api.github.com/repos/test/repo/branches/main/protection?page=1": body("{}"),
            "https://api.github.com/repos/test/repo/branches/main/protection?page=2": body("{}"),
        },
    )

def test_fail_mock_http_invalid_key():
    eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        mock_http={
            "https://api.github.com": body("{}"),
        },
    )

# branch_protection_reviews declares provider_traits: [github]. When
# provider_traits_present lists other traits but excludes it, the rule type
# is not applicable to the test provider, and eval() reports a skip rather
# than pass/fail/error. This also exercises parseProviderTraitsList against
# real short trait names (the same spelling used in rule type YAML), not
# just the trivial empty-list case.
def test_skip_eval_missing_provider_trait():
    res = eval(
        rule="branch_protection_reviews",
        entity={"owner": "test", "name": "repo"},
        profile={"required_reviews": 2},
        provider_traits_present=["git", "rest"],
    )
    assert.eq(res["status"], "skip")
    assert.true(res["message"] != "")

def test_json():
    obj = {"key": "value", "list": [1, 2, None], "nested": [{"bool": True}]}
    json_str = json.encode(obj)
    assert.eq('{"key":"value","list":[1,2,null],"nested":[{"bool":true}]}', json_str)
    got = json.decode(json_str)
    assert.eq(obj, got)
