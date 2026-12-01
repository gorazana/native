"""Create an immutable package minor tag after an explicitly approved manual CI run."""

import json
import os
import re
from pathlib import Path
import sys
import urllib.error
import urllib.request


REPOSITORY = "gorazana/native"
BASELINE_MINOR = 1

SHA = re.compile(r"[0-9a-f]{40}")
STABLE_TAG = re.compile(r"refs/tags/v0\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")
MARKER = "[release:next-minor]"


class ReleaseError(Exception):
    pass


class APIError(ReleaseError):
    def __init__(self, status, message):
        super().__init__(message)
        self.status = status


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class GitHubAPI:
    def __init__(self, token, opener=None):
        if not token:
            raise ReleaseError("The job's GitHub token is required")
        self.opener = opener or urllib.request.build_opener(NoRedirect)
        self.headers = {
            "Authorization": "Bearer " + token,
            "Accept": "application/vnd.github+json",
            "Content-Type": "application/json",
            "X-GitHub-Api-Version": "2026-03-10",
        }

    def __call__(self, path, payload=None):
        method = "GET" if payload is None else "POST"
        request = urllib.request.Request(
            f"https://api.github.com/repos/{REPOSITORY}" + path,
            data=None if payload is None else json.dumps(payload).encode(),
            headers=self.headers,
            method=method,
        )
        try:
            with self.opener.open(request, timeout=30) as response:
                if response.status != (200 if payload is None else 201):
                    raise ReleaseError("Unexpected GitHub API response status")
                # matching-refs is not paginated; never silently accept a partial list.
                if 'rel="next"' in response.headers.get("Link", ""):
                    raise ReleaseError("Unexpected paginated GitHub API response")
                return json.load(response)
        except urllib.error.HTTPError as error:
            raise APIError(error.code, f"GitHub API {method} {path}: HTTP {error.code}") from None
        except (urllib.error.URLError, TimeoutError, ValueError) as error:
            raise ReleaseError("GitHub API transport or JSON response failed") from error


def git_object(value):
    if not isinstance(value, dict) or value.get("type") not in ("commit", "tag"):
        raise ReleaseError("Expected a Git commit or annotated tag object")
    sha = value.get("sha")
    if not isinstance(sha, str) or not SHA.fullmatch(sha):
        raise ReleaseError("Unexpected Git object SHA")
    return value["type"], sha


def reference(value, expected=None):
    if not isinstance(value, dict) or not isinstance(value.get("ref"), str):
        raise ReleaseError("Unexpected Git reference response")
    name = value["ref"]
    if (expected is not None and name != expected) or (expected is None and not name.startswith("refs/tags/")):
        raise ReleaseError("GitHub returned an unexpected reference")
    git_object(value.get("object"))
    return value


def target_commit(api, value):
    kind, sha = git_object(value["object"])
    seen = set()
    while kind == "tag":
        if sha in seen or len(seen) >= 8:
            raise ReleaseError("Annotated tag chain is cyclic or exceeds eight objects")
        seen.add(sha)
        annotated = api("/git/tags/" + sha)
        if not isinstance(annotated, dict) or annotated.get("sha") != sha:
            raise ReleaseError("Unexpected annotated tag response")
        kind, sha = git_object(annotated.get("object"))
    return sha


def declared_release(source):
    def unique_fields(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ReleaseError("Duplicate field in module.json")
            result[key] = value
        return result

    try:
        manifest = json.loads(source, object_pairs_hook=unique_fields)
    except ValueError as error:
        raise ReleaseError("Expected a valid module.json") from error
    if not isinstance(manifest, dict) or manifest.get("package") != f"github.com/{REPOSITORY}":
        raise ReleaseError("module.json must declare this package")
    version = manifest.get("version")
    if not isinstance(version, str) or not re.fullmatch(r"0\.(?:0|[1-9][0-9]*)\.0", version):
        raise ReleaseError("Expected one literal 0.N.0 version in module.json")
    return "v" + version


def create_release(api, environ, event, tag):
    if (environ.get("GITHUB_REPOSITORY") != REPOSITORY
            or environ.get("GITHUB_REF") != "refs/heads/main"
            or environ.get("GITHUB_EVENT_NAME") != "workflow_dispatch"):
        raise ReleaseError(f"Release tagging requires an approved manual run on {REPOSITORY} main")
    sha = environ.get("GITHUB_SHA", "")
    if not isinstance(sha, str) or not SHA.fullmatch(sha):
        raise ReleaseError("The verified commit must be a complete lowercase Git SHA")
    if not isinstance(event, dict):
        raise ReleaseError("Expected a GitHub release approval event")
    repository = event.get("repository")
    inputs = event.get("inputs")
    approval = inputs.get("release_minor") if isinstance(inputs, dict) else None
    # GitHub's event payload may encode a boolean input as its string value.
    # Accept neither other truthy values nor a tag named "main".
    if (not isinstance(repository, dict) or repository.get("full_name") != REPOSITORY
            or event.get("ref") not in ("main", "refs/heads/main")
            or (approval is not True and approval != "true")):
        raise ReleaseError("Manual payload does not explicitly approve a release on main")
    # A dispatch has no authoritative push head_commit. Read the immutable
    # Git commit instead of manufacturing or trusting push payload fields.
    commit = api("/git/commits/" + sha)
    if (not isinstance(commit, dict) or commit.get("sha") != sha
            or not isinstance(commit.get("message"), str) or MARKER not in commit["message"]):
        raise ReleaseError("The verified main commit does not approve the next minor release")

    def require_current_main():
        current = reference(api("/git/ref/heads/main"), "refs/heads/main")
        if git_object(current["object"]) != ("commit", sha):
            raise ReleaseError("main moved after verification; no further tag will be created")

    tag_ref = "refs/tags/" + tag
    if not STABLE_TAG.fullmatch(tag_ref) or not tag.endswith(".0"):
        raise ReleaseError("Expected a stable v0 minor release declaration")

    def existing_release(item):
        if target_commit(api, item) != sha:
            raise ReleaseError(f"{tag} already points to another commit; no tag was written")
        require_current_main()
        return tag, False

    require_current_main()
    tags = api("/git/matching-refs/tags/")
    if not isinstance(tags, list):
        raise ReleaseError("Expected the complete Git tag reference list")
    by_ref = {}
    latest_minor = BASELINE_MINOR
    for item in tags:
        name = reference(item)["ref"]
        if name in by_ref:
            raise ReleaseError("Duplicate tag reference in GitHub response")
        by_ref[name] = item
        match = STABLE_TAG.fullmatch(name)
        if match:
            latest_minor = max(latest_minor, int(match[1]))
    if tag_ref in by_ref:
        return existing_release(by_ref[tag_ref])
    expected = f"v0.{latest_minor + 1}.0"
    if tag != expected:
        raise ReleaseError(f"Candidate declares {tag}, but the next stable minor is {expected}; no tag was written")
    for name, item in by_ref.items():
        match = STABLE_TAG.fullmatch(name)
        if match and int(match[1]) >= BASELINE_MINOR and match[2] == "0" and target_commit(api, item) == sha:
            raise ReleaseError(f"This commit is already released as {name}; no tag was written")

    require_current_main()
    try:
        created = api("/git/refs", {"ref": tag_ref, "sha": sha})
    except APIError as error:
        if error.status != 422:
            raise
        # Distinguish an identical concurrent release from unrelated validation errors.
        try:
            collision = reference(api("/git/ref/tags/" + tag), tag_ref)
        except APIError as lookup_error:
            if lookup_error.status == 404:
                raise error from None
            raise
        return existing_release(collision)
    created = reference(created, tag_ref)
    if git_object(created["object"]) != ("commit", sha):
        raise ReleaseError("Tag creation returned an unexpected target; inspect GitHub before retrying")
    return tag, True


def main():
    try:
        with open(os.environ["GITHUB_EVENT_PATH"], encoding="utf-8") as source:
            event = json.load(source)
        source = Path(__file__).resolve().parents[2] / "module.json"
        tag, created = create_release(GitHubAPI(os.environ.get("GH_TOKEN")), os.environ, event,
                                      declared_release(source.read_text(encoding="utf-8")))
        action = "Created" if created else "Already released as"
        print(f"{action} {tag} at verified commit {os.environ['GITHUB_SHA']}")
    except (ReleaseError, OSError, ValueError, KeyError) as error:
        print(f"Release gate failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
