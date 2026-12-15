"""Tests for check_release_tokens.py. Run: python3 -m unittest discover -s scripts -p 'test_*.py'"""

import contextlib
import datetime
import http.server
import io
import json
import os
import sys
import threading
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import check_release_tokens  # noqa: E402

TODAY = datetime.date(2026, 12, 15)


class FakeGitHub:
    """A local stand-in for api.github.com. tokens maps a token to what it gets:
    {"status": 200, "push": True, "scopes": "public_repo", "expires": "2027-12-01 00:00:00 UTC"}."""

    def __init__(self, tokens):
        fake = self
        self.tokens = tokens
        self.paths = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                fake.paths.append(self.path)
                token = self.headers.get("Authorization", "").removeprefix("Bearer ")
                answer = fake.tokens.get(token, {"status": 401})
                self.send_response(answer["status"])
                if "scopes" in answer:
                    self.send_header("X-OAuth-Scopes", answer["scopes"])
                if "expires" in answer:
                    self.send_header("GitHub-Authentication-Token-Expiration", answer["expires"])
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                if answer["status"] == 200:
                    # Like GitHub for a fork: the parent carries permissions of its own.
                    body = {
                        "permissions": {"pull": True, "push": answer.get("push", True)},
                        "parent": {"permissions": {"pull": True, "push": False}},
                    }
                    self.wfile.write(json.dumps(body).encode())

            def log_message(self, *args):
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()


class CheckTest(unittest.TestCase):
    def run_check(self, tokens, env):
        fake = FakeGitHub(tokens)
        self.addCleanup(fake.close)
        self.fake = fake
        return check_release_tokens.check(env, fake.url, TODAY)

    def test_accepted_tokens_pass_and_name_their_expiry(self):
        errors, warnings, notices = self.run_check(
            {
                "tap": {"status": 200, "expires": "2027-03-01 10:00:00 UTC"},
                "bucket": {"status": 200},
                "winget": {"status": 200, "scopes": "public_repo", "expires": "2027-12-01 00:00:00 +0000"},
                "signing": {"status": 200},
            },
            {
                "HOMEBREW_TAP_TOKEN": "tap",
                "SCOOP_BUCKET_TOKEN": "bucket",
                "WINGET_TOKEN": "winget",
                "SIGNING_REPO_TOKEN": "signing",
            },
        )
        self.assertEqual(errors, [])
        self.assertEqual(warnings, [])
        self.assertIn("HOMEBREW_TAP_TOKEN is accepted and expires on 2027-03-01.", notices)
        self.assertIn("SCOOP_BUCKET_TOKEN is accepted and has no expiry date.", notices)
        self.assertIn("WINGET_TOKEN is accepted and expires on 2027-12-01.", notices)
        self.assertIn("SIGNING_REPO_TOKEN is accepted and has no expiry date.", notices)
        self.assertEqual(
            self.fake.paths,
            [
                "/repos/AudDMusic/homebrew-tap",
                "/repos/AudDMusic/scoop-bucket",
                "/repos/AudDMusic/winget-pkgs",
                "/repos/Mihonarium/signing/actions/workflows/sign.yml",
            ],
        )

    def test_a_token_github_rejects_is_an_error_that_names_the_secret(self):
        errors, _, _ = self.run_check({}, {"WINGET_TOKEN": "expired"})
        self.assertEqual(len(errors), 1)
        self.assertIn("WINGET_TOKEN: GitHub does not accept this token", errors[0])
        self.assertIn("Save a new one as the secret WINGET_TOKEN", errors[0])

    def test_a_rejected_signing_token_is_an_error(self):
        errors, _, _ = self.run_check({}, {"SIGNING_REPO_TOKEN": "expired"})
        self.assertEqual(len(errors), 1)
        self.assertIn("SIGNING_REPO_TOKEN: GitHub does not accept this token", errors[0])

    def test_a_token_that_cannot_see_its_repository_is_an_error(self):
        errors, _, _ = self.run_check({"tap": {"status": 404}}, {"HOMEBREW_TAP_TOKEN": "tap"})
        self.assertEqual(
            errors,
            ["HOMEBREW_TAP_TOKEN: GitHub accepts the token, but it cannot see AudDMusic/homebrew-tap (HTTP 404)."],
        )

    def test_a_token_that_cannot_write_is_an_error(self):
        # The parent's permissions in the answer must not count for the fork.
        errors, _, _ = self.run_check(
            {"bucket": {"status": 200, "push": False}}, {"SCOOP_BUCKET_TOKEN": "bucket"}
        )
        self.assertEqual(errors, ["SCOOP_BUCKET_TOKEN: the token cannot write to AudDMusic/scoop-bucket."])

    def test_winget_needs_a_scope_that_reaches_another_owner(self):
        errors, _, _ = self.run_check(
            {"winget": {"status": 200, "scopes": "gist, read:org"}}, {"WINGET_TOKEN": "winget"}
        )
        self.assertEqual(len(errors), 1)
        self.assertIn("lacks the public_repo scope", errors[0])
        errors, _, _ = self.run_check(
            {"winget": {"status": 200, "scopes": "gist, repo, workflow"}}, {"WINGET_TOKEN": "winget"}
        )
        self.assertEqual(errors, [])

    def test_a_winget_token_without_scopes_header_is_a_warning(self):
        errors, warnings, _ = self.run_check({"winget": {"status": 200}}, {"WINGET_TOKEN": "winget"})
        self.assertEqual(errors, [])
        self.assertEqual(len(warnings), 1)
        self.assertIn("WINGET_TOKEN is not a classic token", warnings[0])

    def test_an_expiry_within_thirty_days_is_a_warning(self):
        _, warnings, _ = self.run_check(
            {"tap": {"status": 200, "expires": "2027-01-07 16:39:40 UTC"}}, {"HOMEBREW_TAP_TOKEN": "tap"}
        )
        self.assertEqual(
            warnings,
            ["HOMEBREW_TAP_TOKEN expires on 2027-01-07, in 23 days. Replace it before the next release."],
        )

    def test_an_expiry_github_writes_another_way_is_passed_on(self):
        _, warnings, notices = self.run_check(
            {"tap": {"status": 200, "expires": "next Tuesday"}}, {"HOMEBREW_TAP_TOKEN": "tap"}
        )
        self.assertEqual(warnings, [])
        self.assertIn("HOMEBREW_TAP_TOKEN is accepted; GitHub gives its expiry as next Tuesday.", notices)

    def test_secrets_that_are_not_set_are_notices(self):
        errors, warnings, notices = self.run_check({}, {})
        self.assertEqual(errors, [])
        self.assertEqual(warnings, [])
        self.assertEqual(
            notices,
            [
                "HOMEBREW_TAP_TOKEN is not set: Homebrew is left out of this release.",
                "SCOOP_BUCKET_TOKEN is not set: Scoop is left out of this release.",
                "WINGET_TOKEN is not set: winget is left out of this release.",
                "SIGNING_REPO_TOKEN is not set: the Windows files of this release are not code-signed.",
            ],
        )
        self.assertEqual(self.fake.paths, [])

    def test_github_out_of_reach_is_an_error_after_retries(self):
        with mock.patch.object(check_release_tokens, "RETRY_SECONDS", 0):
            errors, _, _ = check_release_tokens.check(
                {"HOMEBREW_TAP_TOKEN": "tap"}, "http://127.0.0.1:1", TODAY
            )
        self.assertEqual(errors, ["HOMEBREW_TAP_TOKEN: GitHub could not be reached to check the token."])


class MainTest(unittest.TestCase):
    def run_main(self, tokens, env):
        fake = FakeGitHub(tokens)
        self.addCleanup(fake.close)
        out = io.StringIO()
        with mock.patch.dict(os.environ, {**env, "GITHUB_API_URL": fake.url + "/"}, clear=True):
            with contextlib.redirect_stdout(out):
                code = check_release_tokens.main()
        return code, out.getvalue().splitlines()

    def test_main_fails_and_prints_workflow_commands(self):
        code, lines = self.run_main(
            {"tap": {"status": 200}}, {"HOMEBREW_TAP_TOKEN": "tap", "WINGET_TOKEN": "expired"}
        )
        self.assertEqual(code, 1)
        self.assertIn("::notice::HOMEBREW_TAP_TOKEN is accepted and has no expiry date.", lines)
        self.assertTrue(any(line.startswith("::error::WINGET_TOKEN: GitHub does not accept") for line in lines))

    def test_main_passes_when_every_set_token_is_good(self):
        code, lines = self.run_main({"tap": {"status": 200}}, {"HOMEBREW_TAP_TOKEN": "tap"})
        self.assertEqual(code, 0)
        self.assertFalse(any(line.startswith("::error::") for line in lines))

    def test_main_never_prints_a_token(self):
        _, lines = self.run_main({"tap": {"status": 200}}, {"HOMEBREW_TAP_TOKEN": "tap", "WINGET_TOKEN": "s3cr3t"})
        self.assertFalse(any("s3cr3t" in line for line in lines))


if __name__ == "__main__":
    unittest.main()
