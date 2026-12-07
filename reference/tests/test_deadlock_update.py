"""deadlock_update.py: build comparison and sha256 comparison (network mocked)."""
import json
import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import deadlock_update as du  # noqa: E402

NEWS = {"appnews": {"newsitems": [
    {"gid": "111", "title": "Some event", "date": 300, "tags": []},
    {"gid": "222", "title": "Minor Update - 11-30", "date": 200, "tags": ["patchnotes"]},
    {"gid": "100", "title": "Older Update", "date": 100, "tags": ["patchnotes"]},
]}}
STEAMCMD_TOKEN = {"status": "success", "data": {"1422450": {"_missing_token": True, "common": {}}}}
STEAMCMD_BUILD = {"status": "success", "data": {"1422450": {"depots": {"branches": {
    "public": {"buildid": "20123456", "timeupdated": "1796052223"}}}}}}


def fake_get(steamcmd):
    def get(url, timeout=30):
        if url == du.STEAMCMD_URL:
            if isinstance(steamcmd, Exception):
                raise steamcmd
            return steamcmd
        if url == du.NEWS_URL:
            return NEWS
        raise AssertionError(f"unexpected url {url}")
    return get


def test_steam_state_falls_back_to_latest_patch_notes():
    s = du.steam_state(fake_get(STEAMCMD_TOKEN))
    assert s["buildid"] is None
    assert (s["patch_gid"], s["patch_title"]) == ("222", "Minor Update - 11-30")  # not the newer non-patch post
    assert du.build_key(s) == "patch-222"


def test_steam_state_uses_build_id_when_public():
    s = du.steam_state(fake_get(STEAMCMD_BUILD))
    assert (s["buildid"], s["timeupdated"]) == ("20123456", "1796052223")
    assert du.build_key(s) == "build-20123456-patch-222"


def test_steam_state_survives_steamcmd_outage():
    assert du.steam_state(fake_get(OSError("down")))["patch_gid"] == "222"


def test_steam_state_survives_news_outage_with_build_id():
    def get(url):
        if url == du.STEAMCMD_URL:
            return STEAMCMD_BUILD
        raise OSError("news unavailable")

    assert du.steam_state(get)["buildid"] == "20123456"
    with pytest.raises(RuntimeError, match="neither"):
        du.steam_state(lambda url: STEAMCMD_TOKEN if url == du.STEAMCMD_URL else {})


def test_build_changed_rejects_incomparable_signals():
    with pytest.raises(RuntimeError, match="No common Steam signal"):
        du.build_changed({"patch_gid": "1"}, {"buildid": "2"})


@pytest.mark.parametrize("tracked, current, changed", [
    ({"buildid": "1", "patch_gid": "a"}, {"buildid": "1", "patch_gid": "a"}, False),
    ({"buildid": "1", "patch_gid": "a"}, {"buildid": "2", "patch_gid": "a"}, True),
    ({"buildid": None, "patch_gid": "a"}, {"buildid": None, "patch_gid": "b"}, True),
    ({"buildid": None, "patch_gid": "a"}, {"buildid": "7", "patch_gid": "a"}, False),  # build id appeared
    ({"buildid": "1", "patch_gid": "a"}, {"buildid": None, "patch_gid": "a"}, False),  # build id hidden again
    ({"buildid": 5, "patch_gid": "a"}, {"buildid": "5", "patch_gid": "a"}, False),
])
def test_build_changed(tracked, current, changed):
    assert du.build_changed(tracked, current) is changed


def test_issue_body_has_marker_and_checklist():
    body = du.issue_body({"patch_gid": "100", "patch_title": "Old"}, {"patch_gid": "222", "patch_title": "New"})
    assert body.startswith("<!-- deadlock-build:patch-222 -->")
    for item in ("catmod_cli.py fetch", "make test", "sha256", "Docker"):
        assert item in body


def test_cmd_steam_outputs(tmp_path, monkeypatch):
    tracked = tmp_path / "build.json"
    tracked.write_text(json.dumps({"buildid": None, "patch_gid": "100"}))
    monkeypatch.setattr(du, "get_json", fake_get(STEAMCMD_TOKEN))
    out, body = tmp_path / "out", tmp_path / "body.md"
    du.main(["steam", "--tracked", str(tracked), "--github-output", str(out), "--issue-body", str(body)])
    assert out.read_text() == "changed=true\nkey=patch-222\n"
    assert "patch-222" in body.read_text()
    assert json.loads(tracked.read_text())["patch_gid"] == "100"  # no --write: untouched

    du.main(["steam", "--tracked", str(tracked), "--write"])
    assert json.loads(tracked.read_text())["patch_gid"] == "222"


def test_compare_hashes():
    files = [
        ("model", "aa", None),      # pinned, matches
        ("color", "bb", "bb"),      # pinned, game changed (the pin wins over templates/)
        ("rough", None, "cc"),      # unpinned, compared with the local templates/ copy
        ("ao", None, None),         # nothing to compare with
        ("gone", "dd", None),       # removed from the game
    ]
    actual = {"model": "aa", "color": "xx", "rough": "cc", "ao": "ee", "gone": None}
    got = {r.game_path: (r.status, r.against) for r in du.compare_hashes(files, actual)}
    assert got == {
        "model": ("ok", "pin"),
        "color": ("changed", "pin"),
        "rough": ("ok", "templates/"),
        "ao": ("unpinned", ""),
        "gone": ("missing", "pin"),
    }
    text = du.report(du.compare_hashes(files, actual))
    assert "CHANGED  color" in text and "MISSING  gone" in text and "2 file(s) differ" in text


def test_report_all_ok():
    assert "match" in du.report(du.compare_hashes([("m", "aa", None)], {"m": "aa"}))


def test_report_unpinned_is_not_a_verified_match():
    text = du.report(du.compare_hashes([("m", None, None)], {"m": "aa"}))
    assert "could not be verified" in text
    assert "match the expected" not in text
