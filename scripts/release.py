#!/usr/bin/env python3
"""Releases Pillars to every platform with one command.

  scripts/release.py 0.1.0-alpha.7 --dry-run          show what would happen
  scripts/release.py 0.1.0-alpha.7                    release every platform
  scripts/release.py 0.1.0-alpha.7 --only windows     put only this one on the site

It tests and builds main on GitHub, adds the Mac app, and moves pilrs.org to the new
version. Each step looks at what is already public, so after a failure, or to add a
platform later, run the same command again.

Needs only Python and a signed-in gh. The Mac app is built, signed and notarized on
the Mac that runs this, never on a hosted one: SIGN_IDENTITY, NOTARY_PROFILE and
NOTARY_KEYCHAIN (see scripts/mac-app.sh) come from the environment or from
~/.pillars-signing/release.env. Elsewhere the Mac app is left out and the command
ends with status 3.
"""
import argparse, base64, hashlib, json, os, pathlib, platform, re, shlex, struct, subprocess, sys, tempfile, time, urllib.request

CODE, SITE = "pillars-infra/among-clusters", "pillars-infra/cluster-website"
SIGNING = pathlib.Path.home() / ".pillars-signing"

# To add a platform: give its file in the release and, if the workflow edge-node.yaml
# does not build it, the function that does. "record" is its file on the site.
PLATFORMS = {
    "mac": {"file": "Pillars-{}.zip", "record": "scripts/pillars-mac.json", "build": "build_mac"},
    "windows": {"file": "Pillars-{}-setup.exe", "record": "scripts/pillars-windows.json"},
    "linux": {"file": "among-node-linux-amd64"},  # command line; the site links to the release
}


class Stop(Exception):
    pass


def gh(path, *args, method="GET", data=None, missing_ok=False):
    command = ["gh", "api", "-X", method, path, *args]
    if data is not None:
        command += ["--input", "-"]
    done = subprocess.run(command, input=None if data is None else json.dumps(data).encode(), capture_output=True)
    if done.returncode:
        if missing_ok and b"HTTP 404" in done.stderr:
            return None
        raise Stop(f"gh api {path}: {done.stderr.decode().strip()}")
    return json.loads(done.stdout) if done.stdout.strip() else None


def wait(what, probe, minutes, every=20):
    """Returns the first true answer of probe."""
    print(f"  waiting for {what}", flush=True)
    end = time.monotonic() + minutes * 60
    while True:
        answer = probe()
        if answer:
            return answer
        if time.monotonic() > end:
            raise Stop(f"gave up waiting for {what}; run the same command again to go on")
        time.sleep(every)


def release_of(version):
    return gh(f"repos/{CODE}/releases/tags/node-v{version}", missing_ok=True)


def assets(release):
    return {asset["name"]: asset for asset in release["assets"] if asset["state"] == "uploaded"}


def changes():
    """What main has gained since the last release, newest first."""
    head = gh(f"repos/{CODE}/commits/main")["sha"]
    last = next((r["tag_name"] for r in gh(f"repos/{CODE}/releases?per_page=100") if r["tag_name"].startswith("node-v")), None)
    if not last:
        return head, "nothing", []
    commits = gh(f"repos/{CODE}/compare/{last}...{head}")["commits"]
    return head, last, [c["commit"]["message"].splitlines()[0] for c in reversed(commits)]


def build_on_github(version, head):
    path = f"repos/{CODE}/actions/workflows/edge-node.yaml"
    before = {run["id"] for run in gh(f"{path}/runs?event=workflow_dispatch&per_page=20")["workflow_runs"]}
    gh(f"{path}/dispatches", method="POST", data={"ref": "main", "inputs": {"version": version}})

    def started():
        runs = gh(f"{path}/runs?event=workflow_dispatch&per_page=20")["workflow_runs"]
        return next((run for run in runs if run["id"] not in before), None)

    run = wait("the build to start", started, 5, 5)
    print(f"  {run['html_url']}")
    if run["head_sha"] != head:
        gh(f"repos/{CODE}/actions/runs/{run['id']}/cancel", method="POST")
        raise Stop("main changed a moment ago, so the build was cancelled; look at the changes and run this again")

    def finished():
        now = gh(f"repos/{CODE}/actions/runs/{run['id']}")
        return now if now["status"] == "completed" else None

    if wait("the tests and builds", finished, 60)["conclusion"] != "success":
        raise Stop(f"the build failed, nothing was published: {run['html_url']}")


def mac_settings():
    """Why the Mac app cannot be built here, or None, and the settings for it."""
    settings = dict(os.environ)
    if platform.system() != "Darwin":
        return "it can only be built on the Mac that holds the certificate", settings
    file = SIGNING / "release.env"
    if file.exists():
        for line in shlex.split(file.read_text(), comments=True):
            name, _, value = line.partition("=")
            settings.setdefault(name, os.path.expandvars(value))
    lacking = [name for name in ("SIGN_IDENTITY", "NOTARY_PROFILE") if not settings.get(name)]
    return (f"{' and '.join(lacking)} not set" if lacking else None), settings


def build_mac(version, commit, folder):
    settings = mac_settings()[1]
    root = pathlib.Path(__file__).resolve().parent.parent
    source = folder / "source"
    subprocess.run(["git", "-C", root, "fetch", "--quiet", "origin", commit], check=True)
    subprocess.run(["git", "-C", root, "worktree", "add", "--quiet", "--detach", source, commit], check=True)
    try:
        # The wrapper opens the signing keychain for this one command only.
        wrapper = [SIGNING / "with-signing.sh"] if (SIGNING / "with-signing.sh").exists() else []
        subprocess.run([*wrapper, source / "scripts/mac-app.sh", version, folder / "out"], cwd=source, env=settings, check=True)
    finally:
        subprocess.run(["git", "-C", root, "worktree", "remove", "--force", source], check=False)
    return folder / "out" / PLATFORMS["mac"]["file"].format(version)


def upload(release, file):
    url = release["upload_url"].split("{")[0] + "?name=" + file.name
    done = subprocess.run(["gh", "api", "-X", "POST", url, "-H", "Content-Type: application/octet-stream", "--input", file], capture_output=True)
    if done.returncode:
        raise Stop(f"uploading {file.name}: {done.stderr.decode().strip()}")


def signed(program):
    """Tells whether a Windows program carries a signature (its certificate table)."""
    header = struct.unpack_from("<I", program, 0x3C)[0]
    if program[:2] != b"MZ" or program[header:header + 4] != b"PE\0\0":
        raise Stop("the Windows installer is not a Windows program")
    optional = header + 24
    tables = optional + (112 if struct.unpack_from("<H", program, optional)[0] == 0x20B else 96)
    return struct.unpack_from("<I", program, tables + 4 * 8 + 4)[0] > 0


def drop_unsigned(folder):
    """Only signed Windows apps are offered to the public."""
    for file in pathlib.Path(folder).glob(PLATFORMS["windows"]["file"].format("*")):
        if not signed(file.read_bytes()):
            file.unlink()
            print(f"{file.name} is not signed, so it is left out")


def record(old, version, asset):
    """The site's record of one download, checked against the bytes people will get."""
    with urllib.request.urlopen(asset["browser_download_url"]) as answer:
        content = answer.read()
    digest = hashlib.sha256(content).hexdigest()
    if asset.get("digest") not in (None, "sha256:" + digest) or len(content) != asset["size"]:
        raise Stop(f"{asset['name']} was damaged on the way; run this again")
    new = {**old, "version": version, "file": asset["name"], "source": asset["browser_download_url"], "bytes": len(content), "sha256": digest}
    if asset["name"].endswith(".exe"):
        new["signed"] = signed(content)
    return new


def write_json(value):
    text = json.dumps(value, indent=2, ensure_ascii=False)
    return re.sub(r"\[\s+([^\[\]{}]*?)\s+\]", lambda m: "[" + re.sub(r"\s*\n\s*", " ", m[1]) + "]", text) + "\n"


def site_record(path, ref="main"):
    found = gh(f"repos/{SITE}/contents/{path}?ref={ref}", missing_ok=True)
    return (json.loads(base64.b64decode(found["content"])), found["sha"]) if found else (None, None)


def publish_on_site(version, names, found, intro):
    changed = {}
    for name in names:
        path = PLATFORMS[name]["record"]
        old, blob = site_record(path)
        if old is None:
            raise Stop(f"{SITE} has no {path} yet")
        if old["version"] != version:
            changed[name] = (path, blob, record(old, version, found[PLATFORMS[name]["file"].format(version)]))
    if changed:
        branch = f"release/pillars-{version}-{'-'.join(changed)}"
        base = gh(f"repos/{SITE}/commits/main")["sha"]
        if gh(f"repos/{SITE}/git/ref/heads/{branch}", missing_ok=True) is None:
            gh(f"repos/{SITE}/git/refs", method="POST", data={"ref": f"refs/heads/{branch}", "sha": base})
        title = f"Offer Pillars {version} for {' and '.join(name.capitalize() for name in changed)}"
        for name, (path, _, new) in changed.items():
            now, blob = site_record(path, branch)
            if now != new:
                gh(f"repos/{SITE}/contents/{path}", method="PUT", data={"message": title, "branch": branch, "sha": blob, "content": base64.b64encode(write_json(new).encode()).decode()})
        owner = SITE.split("/")[0]
        pulls = gh(f"repos/{SITE}/pulls?state=open&head={owner}:{branch}")
        body = (intro + "\n\n" if intro else "") + f"Made by `scripts/release.py {version}` in {CODE}. The build downloads each package from the release and refuses it if its size or SHA-256 differ from this record."
        pull = pulls[0] if pulls else gh(f"repos/{SITE}/pulls", method="POST", data={"title": title, "head": branch, "base": "main", "body": body})
        print(f"  {pull['html_url']}")

        def checked():
            head = gh(f"repos/{SITE}/pulls/{pull['number']}")["head"]["sha"]
            runs = gh(f"repos/{SITE}/commits/{head}/check-runs?per_page=100")["check_runs"]
            bad = [run["name"] for run in runs if run["conclusion"] not in (None, "success", "neutral", "skipped")]
            if bad:
                raise Stop(f"checks failed on {pull['html_url']}: {', '.join(bad)}")
            return head if runs and all(run["status"] == "completed" for run in runs) else None

        head = wait("its checks", checked, 20)
        gh(f"repos/{SITE}/pulls/{pull['number']}/merge", method="PUT", data={"merge_method": "squash", "sha": head})
    for name in names:
        page = "https://pilrs.org/downloads/" + pathlib.Path(PLATFORMS[name]["record"]).name

        def live():
            try:
                ask = urllib.request.Request(page + f"?{int(time.time())}", headers={"User-Agent": "pillars-release"})
                with urllib.request.urlopen(ask, timeout=20) as answer:
                    return json.load(answer)["version"] == version
            except (OSError, ValueError, KeyError):
                return False

        wait(f"{version} for {name} on pilrs.org", live, 20)


def main(arguments):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("version")
    parser.add_argument("--only", action="append", choices=PLATFORMS, help="a platform to offer; may be given more than once")
    parser.add_argument("--no-site", action="store_true", help="leave pilrs.org as it is")
    parser.add_argument("--dry-run", action="store_true", help="show the plan and change nothing")
    parser.add_argument("--intro", default="", help="text to start the site's pull request with")
    parser.add_argument("--drop-unsigned", metavar="FOLDER", help=argparse.SUPPRESS)  # for the workflow
    options = parser.parse_args(arguments)
    version, wanted = options.version, [name for name in PLATFORMS if not options.only or name in options.only]
    if not re.fullmatch(r"\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?", version):
        raise Stop(f"not a version: {version}")
    if options.drop_unsigned:
        drop_unsigned(options.drop_unsigned)
        return 0

    release = release_of(version)
    if release:
        print(f"Release {version} exists: {release['html_url']}")
    else:
        head, last, news = changes()
        print(f"Release {version} is new. It builds main at {head[:7]}, which has {len(news)} changes since {last}:")
        for line in news:
            print(f"  - {line}")
    found = assets(release) if release else {}
    later, offered = {}, []
    for name in wanted:
        kind = PLATFORMS[name]
        there = kind["file"].format(version) in found
        if there:
            print(f"{name}: in the release")
        elif "build" not in kind:
            if release and options.only:
                raise Stop(f"{name}: release {version} was made without it; use a new version")
            print(f"{name}: " + ("not in this release" if release else "built and tested on GitHub" + (", left out if not signed" if name == "windows" else "")))
            if release:
                continue
        else:
            reason = mac_settings()[0]
            print(f"{name}: " + (f"left out, {reason}" if reason else "built, signed and notarized on this Mac"))
            if reason:
                later[name] = reason
        if "record" in kind and name not in later:
            offered.append(name)
    if options.no_site:
        offered = []
    print("pilrs.org: " + (f"offers {version} for {', '.join(offered)}" if offered else "not changed"))
    if options.dry_run:
        print("Nothing was changed.")
        return 0

    if not release:
        build_on_github(version, head)
        release = wait("the release", lambda: release_of(version), 5, 5)
        found = assets(release)
    absent = [name for name in wanted if "build" not in PLATFORMS[name] and PLATFORMS[name]["file"].format(version) not in found]
    offered = [name for name in offered if name not in absent]
    commit = gh(f"repos/{CODE}/commits/node-v{version}")["sha"]
    for name in wanted:
        kind = PLATFORMS[name]
        if "build" in kind and name not in later and kind["file"].format(version) not in found:
            print(f"Building {name}")
            with tempfile.TemporaryDirectory() as folder:
                upload(release, globals()[kind["build"]](version, commit, pathlib.Path(folder)))
            found = assets(release_of(version))
    if offered:
        print("Moving pilrs.org")
        publish_on_site(version, offered, found, options.intro)
    print(f"Released {version}: {', '.join(name for name in wanted if name not in later and name not in absent) or 'nothing'}")
    for name in absent:
        print(f"Left out: {name}" + (", because its installer is not signed yet" if name == "windows" else ""))
    for name, reason in later.items():
        print(f"Still to do: {name} ({reason}). Run the same command there.")
    return 3 if later else 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except (Stop, subprocess.CalledProcessError) as problem:
        sys.exit(f"Stopped: {problem}")
