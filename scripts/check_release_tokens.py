#!/usr/bin/env python3
"""Checks the tokens a release uses before the release builds or signs anything.

The release workflow publishes to other repositories with tokens kept as
secrets, and a token can expire between two releases. This script asks GitHub
about each one first, so a token that is no longer accepted stops the run in
its first minute and not after the signatures were approved.

For every token it reports, as GitHub workflow commands:

- a token GitHub does not accept, cannot see its repository with, or cannot
  write with: an error, and the script exits 1;
- the day the token expires: a warning when that is within 30 days;
- a secret that is not set: a notice that its channel is left out, as the
  release workflow does.

It reads HOMEBREW_TAP_TOKEN, SCOOP_BUCKET_TOKEN, WINGET_TOKEN, and
SIGNING_REPO_TOKEN from the environment, and GITHUB_API_URL for the API
(https://api.github.com when unset).
"""

import datetime
import json
import os
import sys
import time
import urllib.error
import urllib.request

# Secret, the repository it pushes to, and what a release without it leaves out.
PUSH_TOKENS = [
    ("HOMEBREW_TAP_TOKEN", "AudDMusic/homebrew-tap", "Homebrew is left out of this release"),
    ("SCOOP_BUCKET_TOKEN", "AudDMusic/scoop-bucket", "Scoop is left out of this release"),
    ("WINGET_TOKEN", "AudDMusic/winget-pkgs", "winget is left out of this release"),
]
SIGNING_TOKEN = "SIGNING_REPO_TOKEN"
SIGNING_WORKFLOW = "repos/Mihonarium/signing/actions/workflows/sign.yml"
# The winget pull request is opened in microsoft/winget-pkgs, a repository of
# another owner. GitHub lets only classic tokens write there, with one of
# these scopes.
WINGET_SCOPES = {"public_repo", "repo"}
EXPIRY_HEADER = "github-authentication-token-expiration"
WARN_DAYS = 30
RETRY_SECONDS = 5


def ask(api, path, token):
    """GETs one API path with the token. Returns (status, headers, parsed body or None)."""
    request = urllib.request.Request(
        f"{api}/{path}",
        headers={
            "Authorization": f"Bearer {token}",
            "Accept": "application/vnd.github+json",
            "User-Agent": "audd-cli-release-check",
        },
    )
    for attempt in range(3):
        try:
            with urllib.request.urlopen(request, timeout=30) as response:
                status, headers, raw = response.status, response.headers, response.read()
        except urllib.error.HTTPError as error:
            if error.code >= 500 and attempt < 2:
                time.sleep(RETRY_SECONDS)
                continue
            return error.code, error.headers, None
        except OSError:  # no connection, or a timeout
            if attempt < 2:
                time.sleep(RETRY_SECONDS)
                continue
            return 0, {}, None
        try:
            return status, headers, json.loads(raw)
        except ValueError:
            return status, headers, None


def expiry(headers, today):
    """The token's expiry as (date, days left), or None when GitHub names none."""
    value = (headers.get(EXPIRY_HEADER) or "").strip()
    if not value:
        return None
    for pattern in ("%Y-%m-%d %H:%M:%S %z", "%Y-%m-%d %H:%M:%S UTC"):
        try:
            day = datetime.datetime.strptime(value, pattern).date()
        except ValueError:
            continue
        return day, (day - today).days
    return value, None


def refusal(name, status, target):
    """The error for a token that did not get a 200, or None."""
    if status == 200:
        return None
    if status == 401:
        return (f"{name}: GitHub does not accept this token (expired, revoked, or mistyped). "
                f"Save a new one as the secret {name}, then run the release again.")
    if status in (403, 404):
        return f"{name}: GitHub accepts the token, but it cannot see {target} (HTTP {status})."
    if status == 0:
        return f"{name}: GitHub could not be reached to check the token."
    return f"{name}: GitHub answered HTTP {status} for {target}."


def check(env, api, today):
    """Returns (errors, warnings, notices) for the tokens in env."""
    errors, warnings, notices = [], [], []

    def note_expiry(name, headers):
        found = expiry(headers, today)
        if found is None:
            notices.append(f"{name} is accepted and has no expiry date.")
        elif found[1] is None:
            notices.append(f"{name} is accepted; GitHub gives its expiry as {found[0]}.")
        elif found[1] <= WARN_DAYS:
            warnings.append(f"{name} expires on {found[0]}, in {found[1]} days. "
                            f"Replace it before the next release.")
        else:
            notices.append(f"{name} is accepted and expires on {found[0]}.")

    for name, repo, without in PUSH_TOKENS:
        token = env.get(name, "")
        if not token:
            notices.append(f"{name} is not set: {without}.")
            continue
        status, headers, body = ask(api, f"repos/{repo}", token)
        problem = refusal(name, status, repo)
        if problem:
            errors.append(problem)
            continue
        if not (body or {}).get("permissions", {}).get("push"):
            errors.append(f"{name}: the token cannot write to {repo}.")
            continue
        if name == "WINGET_TOKEN":
            scopes = headers.get("x-oauth-scopes")
            if scopes is None:
                warnings.append(
                    "WINGET_TOKEN is not a classic token. GitHub lets only classic tokens open a "
                    "pull request in microsoft/winget-pkgs, so the winget step may be refused.")
            elif not WINGET_SCOPES & {s.strip() for s in scopes.split(",")}:
                errors.append(
                    "WINGET_TOKEN: the token lacks the public_repo scope, which opening the pull "
                    "request in microsoft/winget-pkgs needs.")
                continue
        note_expiry(name, headers)

    token = env.get(SIGNING_TOKEN, "")
    if not token:
        notices.append(f"{SIGNING_TOKEN} is not set: the Windows files of this release are not code-signed.")
    else:
        status, headers, _ = ask(api, SIGNING_WORKFLOW, token)
        problem = refusal(SIGNING_TOKEN, status, "the signing workflow")
        if problem:
            errors.append(problem)
        else:
            note_expiry(SIGNING_TOKEN, headers)
    return errors, warnings, notices


def main():
    api = os.environ.get("GITHUB_API_URL", "https://api.github.com").rstrip("/")
    today = datetime.datetime.now(datetime.timezone.utc).date()
    errors, warnings, notices = check(os.environ, api, today)
    for text in notices:
        print(f"::notice::{text}")
    for text in warnings:
        print(f"::warning::{text}")
    for text in errors:
        print(f"::error::{text}")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
