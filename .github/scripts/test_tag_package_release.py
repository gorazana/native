"""Release safety tests; the GitHub API is kept entirely in memory."""

import copy
import importlib.util
import io
import json
from pathlib import Path
import unittest
import urllib.error


SPEC = importlib.util.spec_from_file_location(
    "tag_package_release", Path(__file__).with_name("tag-package-release.py")
)
release = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(release)

VERIFIED = "1" * 40
OLDER = "2" * 40
ANNOTATED = "3" * 40
ENV = {
    "GITHUB_REPOSITORY": "gorazana/native",
    "GITHUB_REF": "refs/heads/main",
    "GITHUB_EVENT_NAME": "workflow_dispatch",
    "GITHUB_SHA": VERIFIED,
}
EVENT = {
    "repository": {"full_name": "gorazana/native"},
    "ref": "refs/heads/main",
    "inputs": {"release_minor": "true"},
}
MANUAL_ENV = ENV
MANUAL_EVENT = EVENT


def ref(name, sha, kind="commit"):
    return {"ref": name, "object": {"type": kind, "sha": sha}}


class MemoryAPI:
    def __init__(self, tags=()):
        self.tags = {item["ref"]: copy.deepcopy(item) for item in tags}
        self.main = VERIFIED
        self.tag_objects = {}
        self.before_create = None
        self.after_list = None
        self.create_error = None
        self.created_response = None
        self.create_attempts = 0
        self.reads = []
        self.commit = {"sha": VERIFIED, "message": "Approved release [release:next-minor]"}

    def __call__(self, path, payload=None):
        if payload is not None:
            if path != "/git/refs":
                raise AssertionError("Only creating new refs is permitted")
            self.create_attempts += 1
            if self.before_create:
                self.before_create(self, payload)
            if self.create_error:
                raise release.APIError(self.create_error, "Rejected create")
            if payload["ref"] in self.tags:
                raise release.APIError(422, "Reference already exists")
            created = ref(payload["ref"], payload["sha"])
            self.tags[payload["ref"]] = created
            return self.created_response if self.created_response is not None else created
        self.reads.append(path)
        if path.startswith("/git/commits/"):
            return copy.deepcopy(self.commit)
        if path == "/git/ref/heads/main":
            return ref("refs/heads/main", self.main)
        if path == "/git/matching-refs/tags/":
            result = copy.deepcopy(list(self.tags.values()))
            if self.after_list:
                self.after_list(self)
            return result
        if path.startswith("/git/ref/tags/"):
            name = "refs/" + path.removeprefix("/git/ref/")
            if name not in self.tags:
                raise release.APIError(404, "Reference not found")
            return copy.deepcopy(self.tags[name])
        if path.startswith("/git/tags/"):
            return copy.deepcopy(self.tag_objects[path.rsplit("/", 1)[1]])
        raise AssertionError("Unexpected API operation: " + path)


class ReleaseTests(unittest.TestCase):
    def run_release(self, api, env=None, event=None, tag="v0.2.0"):
        return release.create_release(api, ENV if env is None else env, EVENT if event is None else event, tag)

    def test_published_native_patch_is_followed_by_v020(self):
        api = MemoryAPI([ref("refs/tags/v0.1.2", OLDER)])
        self.assertEqual(self.run_release(api), ("v0.2.0", True))
        self.assertEqual(api.tags["refs/tags/v0.1.2"]["object"]["sha"], OLDER)

    def test_existing_v010_is_followed_by_v020(self):
        api = MemoryAPI([ref("refs/tags/v0.1.0", OLDER)])
        self.assertEqual(self.run_release(api), ("v0.2.0", True))
        self.assertEqual(api.tags["refs/tags/v0.2.0"]["object"]["sha"], VERIFIED)
        self.assertEqual(api.tags["refs/tags/v0.1.0"]["object"]["sha"], OLDER)

    def test_existing_v020_is_followed_by_v030(self):
        api = MemoryAPI([ref("refs/tags/v0.2.0", OLDER)])
        self.assertEqual(self.run_release(api, tag="v0.3.0"), ("v0.3.0", True))

    def test_empty_tags_still_start_at_v020(self):
        self.assertEqual(self.run_release(MemoryAPI()), ("v0.2.0", True))

    def test_patch_release_reserves_its_minor(self):
        api = MemoryAPI([ref("refs/tags/v0.3.2", OLDER), ref("refs/tags/v0.7.0-rc.1", OLDER)])
        self.assertEqual(self.run_release(api, tag="v0.4.0"), ("v0.4.0", True))

    def test_rerun_does_not_create_a_second_release(self):
        api = MemoryAPI([ref("refs/tags/v0.1.0", OLDER)])
        self.run_release(api)
        self.assertEqual(self.run_release(api), ("v0.2.0", False))
        self.assertEqual(set(api.tags), {"refs/tags/v0.1.0", "refs/tags/v0.2.0"})
        self.assertEqual(api.create_attempts, 1)

    def test_annotated_release_is_idempotent(self):
        api = MemoryAPI([ref("refs/tags/v0.2.0", ANNOTATED, "tag")])
        api.tag_objects[ANNOTATED] = {"sha": ANNOTATED, "object": {"type": "commit", "sha": VERIFIED}}
        self.assertEqual(self.run_release(api), ("v0.2.0", False))
        self.assertEqual(api.create_attempts, 0)

    def test_annotated_tag_cycle_is_rejected(self):
        api = MemoryAPI([ref("refs/tags/v0.2.0", ANNOTATED, "tag")])
        api.tag_objects[ANNOTATED] = {"sha": ANNOTATED, "object": {"type": "tag", "sha": ANNOTATED}}
        with self.assertRaises(release.ReleaseError):
            self.run_release(api)
        self.assertEqual(api.create_attempts, 0)

    def test_main_moved_before_start_is_rejected(self):
        api = MemoryAPI()
        api.main = OLDER
        with self.assertRaises(release.ReleaseError):
            self.run_release(api)
        self.assertEqual(api.tags, {})

    def test_main_moved_during_selection_is_rejected(self):
        api = MemoryAPI()
        api.after_list = lambda state: setattr(state, "main", OLDER)
        with self.assertRaises(release.ReleaseError):
            self.run_release(api)
        self.assertEqual(api.create_attempts, 0)

    def test_collision_with_another_commit_never_advances(self):
        api = MemoryAPI([ref("refs/tags/v0.4.0", OLDER)])
        api.before_create = lambda state, payload: state.tags.update({payload["ref"]: ref(payload["ref"], OLDER)})
        with self.assertRaisesRegex(release.ReleaseError, "v0.5.0 already points"):
            self.run_release(api, tag="v0.5.0")
        self.assertEqual(api.create_attempts, 1)
        self.assertEqual(set(api.tags), {"refs/tags/v0.4.0", "refs/tags/v0.5.0"})
        self.assertEqual(api.tags["refs/tags/v0.5.0"]["object"]["sha"], OLDER)

    def test_collision_with_same_commit_is_idempotent(self):
        api = MemoryAPI()
        api.before_create = lambda state, payload: state.tags.update({payload["ref"]: ref(payload["ref"], VERIFIED)})
        self.assertEqual(self.run_release(api), ("v0.2.0", False))
        self.assertEqual(set(api.tags), {"refs/tags/v0.2.0"})

    def test_declared_version_must_be_the_next_minor(self):
        for latest, declared in [("v0.3.0", "v0.5.0"), ("v0.5.1", "v0.5.0")]:
            api = MemoryAPI([ref("refs/tags/" + latest, OLDER)])
            with self.assertRaisesRegex(release.ReleaseError, "next stable minor"):
                self.run_release(api, tag=declared)
            self.assertEqual(api.create_attempts, 0)

    def test_existing_declared_tag_belongs_to_another_commit(self):
        api = MemoryAPI([ref("refs/tags/v0.5.0", OLDER)])
        with self.assertRaisesRegex(release.ReleaseError, "already points"):
            self.run_release(api, tag="v0.5.0")
        self.assertEqual(api.create_attempts, 0)

    def test_cannot_release_same_commit_under_another_minor(self):
        api = MemoryAPI([ref("refs/tags/v0.4.0", VERIFIED)])
        with self.assertRaisesRegex(release.ReleaseError, "already released"):
            self.run_release(api, tag="v0.5.0")
        self.assertEqual(api.create_attempts, 0)

    def test_manifest_declares_one_stable_minor_for_this_package(self):
        manifest = {"version": "0.2.0", "package": "github.com/gorazana/native"}
        self.assertEqual(release.declared_release(json.dumps(manifest)), "v0.2.0")
        for version in (None, 4, True, "", "v0.2.0", "0.02.0", "0.2.1", "0.2.0-rc.1", "1.0.0"):
            with self.subTest(version=version), self.assertRaises(release.ReleaseError):
                release.declared_release(json.dumps({**manifest, "version": version}))
        for source in ("", "{", "[]", "null", "{}",
                       json.dumps({**manifest, "package": "github.com/someone/other"}),
                       '{"package":"github.com/gorazana/native","version":"0.2.0","version":"0.3.0"}'):
            with self.subTest(source=source), self.assertRaises(release.ReleaseError):
                release.declared_release(source)

    def test_unrelated_422_is_not_treated_as_a_race(self):
        api = MemoryAPI()
        api.create_error = 422
        with self.assertRaises(release.ReleaseError):
            self.run_release(api)
        self.assertEqual(api.create_attempts, 1)
        self.assertEqual(api.tags, {})

    def test_api_failure_does_not_retry_a_write(self):
        for code in (401, 403, 409, 500):
            with self.subTest(code=code):
                api = MemoryAPI()
                api.create_error = code
                with self.assertRaises(release.ReleaseError):
                    self.run_release(api)
                self.assertEqual(api.create_attempts, 1)

    def test_unexpected_created_reference_is_reported(self):
        for response in ([], ref("refs/tags/v0.08.0", VERIFIED), ref("refs/tags/v0.2.0", OLDER), ref("refs/tags/v0.2.0", VERIFIED, "tag")):
            with self.subTest(response=response):
                api = MemoryAPI()
                api.created_response = response
                with self.assertRaises(release.ReleaseError):
                    self.run_release(api)
                self.assertEqual(api.create_attempts, 1)

    def test_invalid_context_is_rejected_before_api_calls(self):
        def unused_api(*args, **kwargs):
            self.fail("Invalid context must not reach GitHub")

        for key, value in (("GITHUB_REPOSITORY", "someone/core"), ("GITHUB_REF", "refs/heads/a1/ui-phase1"), ("GITHUB_EVENT_NAME", "push"), ("GITHUB_SHA", "1234567"), ("GITHUB_SHA", "A" * 40)):
            with self.subTest(key=key, value=value):
                with self.assertRaises(release.ReleaseError):
                    self.run_release(unused_api, {**ENV, key: value})

    def test_marker_on_a_push_never_authorizes_a_release(self):
        def unused_api(*args, **kwargs):
            self.fail("A push must not reach GitHub, even with an approval marker")

        event = {
            "repository": {"full_name": "gorazana/native"},
            "ref": "refs/heads/main",
            "after": VERIFIED,
            "deleted": False,
            "head_commit": {"id": VERIFIED, "message": "Approved release [release:next-minor]"},
        }
        with self.assertRaises(release.ReleaseError):
            self.run_release(unused_api, env={**ENV, "GITHUB_EVENT_NAME": "push"}, event=event)

    def test_baseline_release_cannot_be_reissued_as_the_next_minor(self):
        api = MemoryAPI([ref("refs/tags/v0.1.0", VERIFIED)])
        with self.assertRaisesRegex(release.ReleaseError, "already released"):
            self.run_release(api, tag="v0.2.0")
        self.assertEqual(api.create_attempts, 0)

    def test_malformed_tag_list_fails_closed(self):
        for response in ({}, [ref("refs/heads/main", VERIFIED)], [ref("refs/tags/v0.2.0", "short")], [ref("refs/tags/v0.2.0", OLDER)] * 2):
            with self.subTest(response=response):
                api = MemoryAPI()

                def malformed(path, payload=None):
                    return response if path == "/git/matching-refs/tags/" else api(path, payload)

                with self.assertRaises(release.ReleaseError):
                    self.run_release(malformed)
                self.assertEqual(api.create_attempts, 0)


class ManualReleaseTests(unittest.TestCase):
    def run_release(self, api, env=None, event=None, tag="v0.2.0"):
        return release.create_release(api, MANUAL_ENV if env is None else env,
                                      MANUAL_EVENT if event is None else event, tag)

    def test_manual_approval_uses_actual_commit_and_accepts_explicit_main_forms(self):
        for event_ref in ("main", "refs/heads/main"):
            for approval in (True, "true"):
                with self.subTest(ref=event_ref, approval=approval):
                    api = MemoryAPI()
                    event = {**MANUAL_EVENT, "ref": event_ref, "inputs": {"release_minor": approval}}
                    self.assertNotIn("head_commit", event)
                    self.assertEqual(self.run_release(api, event=event), ("v0.2.0", True))
                    self.assertIn("/git/commits/" + VERIFIED, api.reads)
                    self.assertEqual(api.tags["refs/tags/v0.2.0"]["object"]["sha"], VERIFIED)

    def test_missing_false_or_malformed_approval_never_reaches_api(self):
        def unused_api(*args, **kwargs):
            self.fail("Unapproved manual event must not reach GitHub")

        approvals = (None, False, "false", "True", "TRUE", " true ", "yes", "1", "", 1, 0, 1.0, {}, [])
        events = [{**MANUAL_EVENT, "inputs": {"release_minor": value}} for value in approvals]
        events.extend({**MANUAL_EVENT, "inputs": value} for value in ({}, None, [], "true", True))
        events.append({key: value for key, value in MANUAL_EVENT.items() if key != "inputs"})
        for event in events:
            with self.subTest(event=event), self.assertRaises(release.ReleaseError):
                self.run_release(unused_api, event=event)

    def test_invalid_manual_context_never_reaches_api(self):
        def unused_api(*args, **kwargs):
            self.fail("Invalid manual context must not reach GitHub")

        changes = (("GITHUB_REPOSITORY", "someone/core"), ("GITHUB_REF", "main"),
                   ("GITHUB_REF", "refs/tags/main"), ("GITHUB_REF", "refs/heads/other"),
                   ("GITHUB_EVENT_NAME", "pull_request"), ("GITHUB_EVENT_NAME", "push"),
                   ("GITHUB_SHA", "1234567"), ("GITHUB_SHA", "A" * 40),
                   ("GITHUB_SHA", None), ("GITHUB_SHA", 1))
        for key, value in changes:
            with self.subTest(key=key, value=value), self.assertRaises(release.ReleaseError):
                self.run_release(unused_api, env={**MANUAL_ENV, key: value})

    def test_inconsistent_manual_payload_never_reaches_api(self):
        def unused_api(*args, **kwargs):
            self.fail("Inconsistent manual payload must not reach GitHub")

        changes = ({"repository": None}, {"repository": {}}, {"repository": []},
                   {"repository": {"full_name": "someone/core"}}, {"ref": None},
                   {"ref": "refs/tags/main"}, {"ref": "refs/heads/other"},
                   {"ref": "main/other"}, {"ref": "refs/heads/main/"})
        for change in changes:
            with self.subTest(change=change), self.assertRaises(release.ReleaseError):
                self.run_release(unused_api, event={**MANUAL_EVENT, **change})
        for event in (None, [], "workflow_dispatch"):
            with self.subTest(event=event), self.assertRaises(release.ReleaseError):
                release.create_release(unused_api, MANUAL_ENV, event, "v0.2.0")

    def test_fake_head_commit_cannot_approve_an_unmarked_actual_commit(self):
        api = MemoryAPI()
        api.commit["message"] = "Ordinary main commit"
        event = {**MANUAL_EVENT, "head_commit": {"id": VERIFIED, "message": release.MARKER}}
        with self.assertRaisesRegex(release.ReleaseError, "commit"):
            self.run_release(api, event=event)
        self.assertEqual(api.create_attempts, 0)
        self.assertEqual(api.tags, {})

    def test_manual_release_does_not_use_push_payload_fields(self):
        api = MemoryAPI()
        event = {**MANUAL_EVENT, "head_commit": {"id": OLDER, "message": "Ordinary commit"},
                 "after": OLDER, "deleted": True}
        self.assertEqual(self.run_release(api, event=event), ("v0.2.0", True))
        self.assertEqual(api.tags["refs/tags/v0.2.0"]["object"]["sha"], VERIFIED)

    def test_actual_commit_response_must_match_sha_and_marker(self):
        invalid = (None, [], {}, {"sha": OLDER, "message": release.MARKER},
                   {"sha": VERIFIED}, {"sha": VERIFIED, "message": None},
                   {"sha": VERIFIED, "message": [release.MARKER]},
                   {"sha": VERIFIED, "message": "[release:next-minor ]"})
        for response in invalid:
            with self.subTest(response=response):
                api = MemoryAPI()
                api.commit = response
                with self.assertRaises(release.ReleaseError):
                    self.run_release(api)
                self.assertEqual(api.create_attempts, 0)
                self.assertEqual(api.tags, {})

    def test_actual_commit_lookup_failure_never_writes(self):
        api = MemoryAPI()

        def unavailable(path, payload=None):
            if path.startswith("/git/commits/"):
                raise release.APIError(404, "Commit unavailable")
            return api(path, payload)

        with self.assertRaises(release.APIError):
            self.run_release(unavailable)
        self.assertEqual(api.create_attempts, 0)
        self.assertEqual(api.tags, {})

    def test_manual_rerun_preserves_existing_tag(self):
        api = MemoryAPI()
        self.assertEqual(self.run_release(api), ("v0.2.0", True))
        self.assertEqual(self.run_release(api), ("v0.2.0", False))
        self.assertEqual(api.create_attempts, 1)
        self.assertEqual(api.reads.count("/git/commits/" + VERIFIED), 2)
        self.assertEqual(set(api.tags), {"refs/tags/v0.2.0"})

    def test_manual_annotated_release_is_idempotent(self):
        api = MemoryAPI([ref("refs/tags/v0.2.0", ANNOTATED, "tag")])
        api.tag_objects[ANNOTATED] = {"sha": ANNOTATED, "object": {"type": "commit", "sha": VERIFIED}}
        self.assertEqual(self.run_release(api), ("v0.2.0", False))
        self.assertEqual(api.create_attempts, 0)

    def test_manual_release_rejects_moved_main_before_start_or_during_selection(self):
        for move_after_list in (False, True):
            with self.subTest(move_after_list=move_after_list):
                api = MemoryAPI()
                if move_after_list:
                    api.after_list = lambda state: setattr(state, "main", OLDER)
                else:
                    api.main = OLDER
                with self.assertRaisesRegex(release.ReleaseError, "main moved"):
                    self.run_release(api)
                self.assertEqual(api.create_attempts, 0)
                self.assertEqual(api.tags, {})

    def test_manual_release_never_retargets_existing_tag(self):
        api = MemoryAPI([ref("refs/tags/v0.2.0", OLDER)])
        with self.assertRaisesRegex(release.ReleaseError, "already points"):
            self.run_release(api)
        self.assertEqual(api.create_attempts, 0)
        self.assertEqual(api.tags["refs/tags/v0.2.0"]["object"]["sha"], OLDER)

    def test_manual_concurrent_tag_keeps_same_and_other_commit_distinct(self):
        for competing_sha in (VERIFIED, OLDER):
            with self.subTest(competing_sha=competing_sha):
                api = MemoryAPI()
                api.before_create = lambda state, payload: state.tags.update({
                    payload["ref"]: ref(payload["ref"], competing_sha)})
                if competing_sha == VERIFIED:
                    self.assertEqual(self.run_release(api), ("v0.2.0", False))
                else:
                    with self.assertRaisesRegex(release.ReleaseError, "already points"):
                        self.run_release(api)
                self.assertEqual(api.create_attempts, 1)
                self.assertEqual(api.tags["refs/tags/v0.2.0"]["object"]["sha"], competing_sha)

    def test_manual_release_preserves_next_minor_and_one_release_per_commit(self):
        api = MemoryAPI([ref("refs/tags/v0.3.0", OLDER)])
        with self.assertRaisesRegex(release.ReleaseError, "next stable minor"):
            self.run_release(api, tag="v0.5.0")
        self.assertEqual(api.create_attempts, 0)
        api = MemoryAPI([ref("refs/tags/v0.2.0", VERIFIED)])
        with self.assertRaisesRegex(release.ReleaseError, "already released"):
            self.run_release(api, tag="v0.3.0")
        self.assertEqual(api.create_attempts, 0)


class Response(io.BytesIO):
    def __init__(self, data, status=200, headers=None):
        super().__init__(json.dumps(data).encode())
        self.status = status
        self.headers = {} if headers is None else headers


class TransportTests(unittest.TestCase):
    def test_transport_uses_exact_get_and_create_contracts(self):
        class Opener:
            def open(self, request, timeout):
                self.request = request
                return Response({"ok": True}, 201 if request.data else 200)

        opener = Opener()
        api = release.GitHubAPI("test-token", opener)
        self.assertEqual(api("/git/ref/heads/main"), {"ok": True})
        self.assertEqual(opener.request.full_url, "https://api.github.com/repos/gorazana/native/git/ref/heads/main")
        self.assertEqual(opener.request.method, "GET")
        api("/git/refs", {"ref": "refs/tags/v0.2.0", "sha": VERIFIED})
        self.assertEqual(opener.request.method, "POST")
        self.assertEqual(json.loads(opener.request.data), {"ref": "refs/tags/v0.2.0", "sha": VERIFIED})

    def test_transport_rejects_unexpected_status_or_incomplete_lists(self):
        for status, headers in ((202, {}), (200, {"Link": '<https://api.github.com/next>; rel="next"'})):
            with self.subTest(status=status, headers=headers):
                class Opener:
                    def open(self, request, timeout):
                        return Response([], status, headers)

                with self.assertRaises(release.ReleaseError):
                    release.GitHubAPI("test-token", Opener())("/git/matching-refs/tags/")

    def test_transport_reports_http_errors_without_credentials(self):
        class Opener:
            def open(self, request, timeout):
                raise urllib.error.HTTPError(request.full_url, 403, "secret response", {}, None)

        with self.assertRaises(release.APIError) as caught:
            release.GitHubAPI("test-secret", Opener())("/git/ref/heads/main")
        self.assertEqual(caught.exception.status, 403)
        self.assertNotIn("secret", str(caught.exception))


if __name__ == "__main__":
    unittest.main()
