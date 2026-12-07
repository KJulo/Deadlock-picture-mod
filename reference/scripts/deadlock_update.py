#!/usr/bin/env python3
"""Detect Deadlock updates that may break the mod's base files (stdlib only).

  deadlock_update.py steam [--tracked docs/deadlock-build.json] [--write]
      Ask Steam whether Deadlock changed since the build recorded in the repo. Used by
      .github/workflows/deadlock-update.yml; --write records the current build (commit it by hand
      once the templates are verified).
  deadlock_update.py check [--citadel DIR]
      Hash the soul container files inside the local game install and compare them with the
      pinned sha256 (or with your fetched templates/ when a file is not pinned).

Steam keeps Deadlock's depots/build id behind an access token (api.steamcmd.net answers
`_missing_token`), so the build id is used when the endpoint has it and the latest official patch
notes post (ISteamNews, tag "patchnotes") is the fallback signal that the game changed.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import sys
import urllib.request
from dataclasses import dataclass
from pathlib import Path

APP_ID = "1422450"
STEAMCMD_URL = f"https://api.steamcmd.net/v1/info/{APP_ID}"
NEWS_URL = ("https://api.steampowered.com/ISteamNews/GetNewsForApp/v2/"
            f"?appid={APP_ID}&count=20&maxlength=1&feeds=steam_community_announcements")
REF = Path(__file__).resolve().parent.parent  # reference/
ROOT = REF.parent
TRACKED = ROOT / "docs" / "deadlock-build.json"
LABEL = "deadlock-update"


# --- Steam build ------------------------------------------------------------------------------

def get_json(url: str, timeout: float = 30) -> dict:
    req = urllib.request.Request(url, headers={"User-Agent": "deadlock-picture-mod-update-check"})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.load(r)


def steam_state(get=None) -> dict:
    """Current Deadlock state: public branch build id (when Steam exposes it) + latest patch notes."""
    get = get or get_json
    state = {"buildid": None, "timeupdated": None, "patch_gid": None, "patch_title": None, "patch_date": None}
    try:
        app = get(STEAMCMD_URL)["data"][APP_ID]
        public = app.get("depots", {}).get("branches", {}).get("public", {})
        state["buildid"] = public.get("buildid")
        state["timeupdated"] = public.get("timeupdated")
    except Exception as e:  # noqa: BLE001 - the news fallback still works
        print(f"steamcmd.net: {e!r}", file=sys.stderr)
    try:
        news = get(NEWS_URL)["appnews"]["newsitems"]
    except Exception as e:  # noqa: BLE001 - a public build id is sufficient
        print(f"Steam news: {e!r}", file=sys.stderr)
        news = []
    patches = [n for n in news if "patchnotes" in n.get("tags", [])] or news
    if patches:
        latest = max(patches, key=lambda n: n.get("date", 0))
        state["patch_gid"] = str(latest["gid"])
        state["patch_title"] = latest.get("title")
        state["patch_date"] = latest.get("date")
    if not state["buildid"] and not state["patch_gid"]:
        raise RuntimeError("Steam returned neither a build id nor patch notes")
    return state


def build_key(state: dict) -> str:
    """Identify both update signals so a new patch is not hidden by an unchanged build id."""
    parts = []
    if state.get("buildid"):
        parts.append(f"build-{state['buildid']}")
    if state.get("patch_gid"):
        parts.append(f"patch-{state['patch_gid']}")
    return "-".join(parts)


def build_changed(tracked: dict, current: dict) -> bool:
    """True when the game moved past the tracked build. Each signal is compared only when both
    sides have it, so gaining or losing the build id does not by itself count as an update."""
    comparable = False
    for k in ("buildid", "patch_gid"):
        if tracked.get(k) and current.get(k) and str(tracked[k]) != str(current[k]):
            return True
        if tracked.get(k) and current.get(k):
            comparable = True
    if not comparable:
        raise RuntimeError("No common Steam signal to compare with the tracked build")
    return False


def issue_body(tracked: dict, current: dict) -> str:
    def show(s):
        if s.get("buildid"):
            return f"build `{s['buildid']}` (timeupdated {s.get('timeupdated')})"
        return f"patch notes «{s.get('patch_title')}» (gid `{s.get('patch_gid')}`)"

    return f"""<!-- deadlock-build:{build_key(current)} -->
Deadlock changed on Steam: {show(tracked)} → {show(current)}.

The mod patches compiled game files (`soul_container.vmdl_c` and its `vtex_c` textures); an update
may have changed them. Checklist:

- [ ] `make fetch` (`catmod_cli.py fetch`) with the updated game
- [ ] `make check-templates`: which files changed vs the pinned sha256
- [ ] `make test`
- [ ] if the model changed: check the layout (`MODEL_LODS`) and update the sha256 in
      `reference/catmod/templates.py` and `backend/internal/templates/templates.go`
- [ ] rebuild and redeploy the Docker image (`make docker`, `make deploy`)
- [ ] `python3 reference/scripts/deadlock_update.py steam --write` and commit
      `docs/deadlock-build.json` to close this issue
"""


def cmd_steam(a) -> int:
    tracked = json.loads(a.tracked.read_text()) if a.tracked.exists() else {}
    current = steam_state()
    changed = not tracked or build_changed(tracked, current)
    print(json.dumps({"tracked": tracked, "current": current, "changed": changed}, indent=2))
    if a.write:
        a.tracked.write_text(json.dumps(current, indent=2) + "\n")
        print("wrote", a.tracked)
    if a.github_output:
        with open(a.github_output, "a") as f:
            f.write(f"changed={'true' if changed else 'false'}\nkey={build_key(current)}\n")
    if a.issue_body:
        a.issue_body.write_text(issue_body(tracked, current))
    return 0


# --- installed game files vs expected sha256 -------------------------------------------------

@dataclass(frozen=True)
class FileCheck:
    game_path: str
    status: str  # ok | changed | missing | unpinned
    expected: str | None
    actual: str | None
    against: str  # "pin" | "templates/" | ""


def sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def compare_hashes(files: list[tuple[str, str | None, str | None]],
                   actual: dict[str, str | None]) -> list[FileCheck]:
    """files: (game_path, pinned sha256 or None, sha256 of the local templates/ copy or None);
    actual: game_path -> sha256 in the installed game (None if the file is gone)."""
    out = []
    for path, pin, local in files:
        got = actual.get(path)
        expected, against = (pin, "pin") if pin else (local, "templates/") if local else (None, "")
        if got is None:
            status = "missing"
        elif expected is None:
            status = "unpinned"
        else:
            status = "ok" if got == expected else "changed"
        out.append(FileCheck(path, status, expected, got, against))
    return out


def report(results: list[FileCheck]) -> str:
    label = {"ok": "OK      ", "changed": "CHANGED ", "missing": "MISSING ", "unpinned": "UNPINNED"}
    lines = []
    for r in results:
        lines.append(f"{label[r.status]} {r.game_path}")
        if r.status == "changed":
            lines.append(f"         expected ({r.against}): {r.expected}")
            lines.append(f"         in the game:  {r.actual}")
        elif r.status == "unpinned":
            lines.append(f"         in the game: {r.actual} (no pinned sha256 and no local templates/ copy)")
    bad = [r for r in results if r.status in ("changed", "missing")]
    if bad:
        lines.append(f"\n{len(bad)} file(s) differ: a Deadlock update touched the base files. "
                     "Run `make fetch` and `make test` before trusting the mod.")
    elif any(r.status == "unpinned" for r in results):
        lines.append("\nSome installed game files could not be verified.")
    else:
        lines.append("\nThe installed game files match the expected ones.")
    return "\n".join(lines)


def check_templates(citadel: Path | None = None) -> list[FileCheck]:
    """Hash the template files inside the installed game (same pak01_dir.vpk `fetch` reads)."""
    sys.path.insert(0, str(REF))
    from catmod import templates  # stdlib only
    import vpk  # installed by `make setup`

    pak = vpk.open(str((citadel or templates.DEFAULT_CITADEL) / "pak01_dir.vpk"))
    files, actual = [], {}
    for t in templates.ALL:
        local = templates.local_path(t)
        files.append((t.game_path, t.sha256, sha256(local.read_bytes()) if local.exists() else None))
        try:
            actual[t.game_path] = sha256(pak[t.game_path].read())
        except KeyError:
            actual[t.game_path] = None
    return compare_hashes(files, actual)


def cmd_check(a) -> int:
    results = check_templates(a.citadel)
    print(report(results))
    return 1 if any(r.status in ("changed", "missing") for r in results) else 0


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("steam")
    s.add_argument("--tracked", type=Path, default=TRACKED)
    s.add_argument("--write", action="store_true", help="record the current build in --tracked")
    s.add_argument("--github-output", help="append changed=/key= to this file ($GITHUB_OUTPUT)")
    s.add_argument("--issue-body", type=Path, help="write the issue markdown here")
    c = sub.add_parser("check")
    c.add_argument("--citadel", type=Path, default=None)
    a = ap.parse_args(argv)
    return cmd_steam(a) if a.cmd == "steam" else cmd_check(a)


if __name__ == "__main__":
    sys.exit(main())
