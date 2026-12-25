import base64, contextlib, hashlib, io, json, pathlib, struct, sys, tempfile, unittest
from unittest import mock

sys.path.insert(0, str(pathlib.Path(__file__).parent))
import release

V = "1.2.3"


def program(signature_size):
    data = bytearray(1024)
    data[:2] = b"MZ"
    struct.pack_into("<I", data, 0x3C, 128)
    data[128:132] = b"PE\0\0"
    struct.pack_into("<H", data, 152, 0x10B)
    struct.pack_into("<I", data, 152 + 96 + 36, signature_size)
    return bytes(data)


class GitHub:
    """As much of GitHub and the site as one release needs."""

    def __init__(self, conclusion="success", signed=True):
        self.conclusion, self.runs, self.release, self.writes, self.head = conclusion, [], None, [], "a" * 40
        self.files = {"scripts/pillars-mac.json": {"version": "1.0.0", "notarized": True}, "scripts/pillars-windows.json": {"version": "1.0.0", "architectures": ["x64"], "signed": True}}
        self.branch, self.pull, self.signed = None, None, signed

    def add(self, name, content):
        self.release["assets"].append({"name": name, "state": "uploaded", "size": len(content), "digest": "sha256:" + hashlib.sha256(content).hexdigest(),
                                       "browser_download_url": "https://files.example/" + name, "content": content})

    def gh(self, path, *args, method="GET", data=None, missing_ok=False):
        path = path.split("repos/pillars-infra/")[1]
        if method != "GET":
            self.writes.append((method, path))
        if "/releases/tags/" in path:
            return self.release
        if "/releases?" in path:
            return [{"tag_name": "v9"}, {"tag_name": "node-v1.0.0"}]
        if "/compare/" in path:
            return {"commits": [{"commit": {"message": "Older\n\nbody"}}, {"commit": {"message": "Newer"}}]}
        if path.endswith("/dispatches"):
            self.runs.append({"id": 7, "html_url": "run", "head_sha": self.head, "status": "completed", "conclusion": self.conclusion})
            if self.conclusion == "success":
                self.release = {"html_url": "release", "upload_url": "https://up.example/1/assets{?name}", "assets": []}
                if self.signed:
                    self.add(f"Pillars-{V}-setup.exe", program(8))
                self.add("among-node-linux-amd64", b"x")
            return None
        if path.endswith("per_page=20"):
            return {"workflow_runs": list(self.runs)}
        if "/actions/runs/" in path:
            return self.runs[0]
        if "/contents/" in path:
            name = path.split("/contents/")[1].split("?")[0]
            if method == "PUT":
                assert data["branch"] == self.branch
                self.files[name] = json.loads(base64.b64decode(data["content"]))
                return None
            return {"content": base64.b64encode(json.dumps(self.files[name]).encode()).decode(), "sha": "blob"}
        if "/git/ref/heads/" in path:
            return {} if self.branch and path.endswith(self.branch) else None
        if path.endswith("/git/refs"):
            self.branch = data["ref"].replace("refs/heads/", "")
            return None
        if "/pulls?" in path:
            return []
        if path.endswith("/pulls"):
            return {"number": 5, "html_url": "pull"}
        if path.endswith("/pulls/5"):
            return {"head": {"sha": "b"}}
        if "/check-runs" in path:
            return {"check_runs": [{"name": "build", "status": "completed", "conclusion": "success"}]}
        if path.endswith("/merge"):
            return None
        if "/commits/" in path:
            return {"sha": "a" * 40}
        raise AssertionError(path)

    def open(self, ask, timeout=None):
        url = ask if isinstance(ask, str) else ask.full_url
        if url.startswith("https://pilrs.org/downloads/"):
            return io.BytesIO(json.dumps(self.files["scripts/" + url.split("/")[-1].split("?")[0]]).encode())
        return io.BytesIO(next(a["content"] for a in self.release["assets"] if url.endswith(a["name"])))


class ReleaseTest(unittest.TestCase):
    def run_release(self, github, *args, system="Linux", settings=(None, {})):
        def build(version, commit, folder):
            file = folder / f"Pillars-{version}.zip"
            file.write_bytes(b"mac")
            return file

        said = io.StringIO()
        with mock.patch.object(release, "gh", github.gh), mock.patch("urllib.request.urlopen", github.open), mock.patch("time.sleep"), \
                mock.patch("platform.system", return_value=system), mock.patch.object(release, "build_mac", build), \
                mock.patch.object(release, "upload", lambda _, file: github.add(file.name, file.read_bytes())), contextlib.redirect_stdout(said):
            if system == "Darwin":
                with mock.patch.object(release, "mac_settings", return_value=settings):
                    return release.main([V, *args]), said.getvalue()
            return release.main([V, *args]), said.getvalue()

    def test_a_dry_run_changes_nothing(self):
        github = GitHub()
        code, said = self.run_release(github, "--dry-run")
        self.assertEqual((code, github.writes), (0, []))
        self.assertIn("2 changes since node-v1.0.0:\n  - Newer\n  - Older\n", said)

    def test_every_platform_at_once_on_the_mac(self):
        github = GitHub()
        code, _ = self.run_release(github, system="Darwin")
        self.assertEqual(code, 0)
        mac, windows = github.files["scripts/pillars-mac.json"], github.files["scripts/pillars-windows.json"]
        self.assertEqual((mac["version"], mac["sha256"], mac["bytes"]), (V, hashlib.sha256(b"mac").hexdigest(), 3))
        self.assertEqual((windows["version"], windows["file"], windows["signed"]), (V, f"Pillars-{V}-setup.exe", True))
        # Again: there is nothing left to do.
        before = len(github.writes)
        self.assertEqual(self.run_release(github, system="Darwin")[0], 0)
        self.assertEqual(len(github.writes), before)

    def test_elsewhere_the_mac_follows_later(self):
        github = GitHub()
        code, said = self.run_release(github)
        self.assertEqual(code, 3)
        self.assertIn("Still to do: mac", said)
        self.assertEqual([github.files[f"scripts/pillars-{name}.json"]["version"] for name in ("mac", "windows")], ["1.0.0", V])
        code, _ = self.run_release(github, system="Darwin")
        self.assertEqual((code, github.files["scripts/pillars-mac.json"]["version"], len(github.runs)), (0, V, 1))

    def test_one_platform_only(self):
        github = GitHub()
        self.assertEqual(self.run_release(github, "--only", "windows", system="Darwin")[0], 0)
        self.assertEqual(github.files["scripts/pillars-mac.json"]["version"], "1.0.0")
        self.assertNotIn(f"Pillars-{V}.zip", release.assets(github.release))

    def test_an_unsigned_windows_app_is_left_out(self):
        github = GitHub(signed=False)
        for _ in range(2):
            code, said = self.run_release(github, system="Darwin")
            self.assertEqual(code, 0)
            self.assertIn("Left out: windows", said)
        self.assertEqual([github.files[f"scripts/pillars-{name}.json"]["version"] for name in ("mac", "windows")], [V, "1.0.0"])
        with self.assertRaisesRegex(release.Stop, "made without it"):
            self.run_release(github, "--only", "windows")

    def test_only_unsigned_windows_apps_are_dropped(self):
        with tempfile.TemporaryDirectory() as folder:
            folder = pathlib.Path(folder)
            for name, size in (("Pillars-1.0.0-setup.exe", 0), ("Pillars-2.0.0-setup.exe", 8), ("among-node-windows-amd64.exe", 0)):
                (folder / name).write_bytes(program(size))
            with contextlib.redirect_stdout(io.StringIO()):
                release.main([V, "--drop-unsigned", str(folder)])
            self.assertEqual(sorted(file.name for file in folder.iterdir()), ["Pillars-2.0.0-setup.exe", "among-node-windows-amd64.exe"])

    def test_a_failed_build_publishes_nothing(self):
        github = GitHub("failure")
        with self.assertRaisesRegex(release.Stop, "nothing was published"):
            self.run_release(github)
        self.assertIsNone(github.branch)

    def test_a_damaged_download_is_refused(self):
        github = GitHub()
        self.run_release(github, "--no-site")
        github.release["assets"][0]["content"] = program(9)
        with self.assertRaisesRegex(release.Stop, "damaged"):
            self.run_release(github)

    def test_signature_and_record_format(self):
        self.assertTrue(release.signed(program(8)))
        self.assertFalse(release.signed(program(0)))
        value = {"a": ["x", "y"], "b": True, "c": None}
        self.assertEqual(json.loads(release.write_json(value)), value)
        self.assertIn('"a": ["x", "y"]', release.write_json(value))


if __name__ == "__main__":
    unittest.main()
