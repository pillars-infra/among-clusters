"""Checks apps/distribution.json, the record of the apps' names and channels."""
import json, pathlib, re, unittest

ROOT = pathlib.Path(__file__).parent.parent
RECORD = json.loads((ROOT / "apps/distribution.json").read_text())


class Distribution(unittest.TestCase):
    def test_names_fit_the_store(self):
        for name in RECORD["names"]["appStore"].values():
            self.assertTrue(2 <= len(name) <= 30, name)

    def test_every_app_language_has_a_name(self):
        for platform in RECORD["platforms"].values():
            for language in platform["languages"]:
                self.assertIn(language, RECORD["names"]["app"])

    def test_builds_are_numbered_upwards(self):
        groups = [group["name"] for group in RECORD["appStore"]["testFlight"]["groups"]]
        for name, platform in RECORD["platforms"].items():
            channel = platform["channels"].get("testFlight")
            if not channel:
                continue
            self.assertIn(name, RECORD["appStore"]["platforms"])
            self.assertIn(channel["group"], groups)
            keys = [([int(part) for part in b["version"].split(".")], b["build"]) for b in channel["builds"]]
            self.assertEqual(keys, sorted(keys))
            self.assertEqual(len(keys), len({str(key) for key in keys}))
            for build in channel["builds"]:
                self.assertRegex(build["commit"], r"^[0-9a-f]{40}$")

    def test_the_mac_app_uses_the_record(self):
        script = (ROOT / "scripts/mac-app.sh").read_text()
        self.assertIn(f"id={RECORD['identifier']}", script)
        self.assertIn("apps/distribution.json", script)
        self.assertEqual(re.search(r"LSMinimumSystemVersion</key><string>([\d.]+)", script)[1], RECORD["platforms"]["macOS"]["minimumSystem"])

    def test_the_iphone_app_uses_the_record(self):
        folder = ROOT / "apps/ios"
        project = (folder / "Pillars.xcodeproj/project.pbxproj").read_text()
        ios = RECORD["platforms"]["iOS"]
        self.assertEqual(set(re.findall(r"PRODUCT_BUNDLE_IDENTIFIER = ([\w.]+);", project)), {RECORD["identifier"]})
        self.assertEqual(set(re.findall(r"IPHONEOS_DEPLOYMENT_TARGET = ([\d.]+);", project)), {ios["minimumSystem"]})
        names = {file.parent.stem: re.search(r'"CFBundleDisplayName" = "(.+)";', file.read_text())[1] for file in folder.glob("Pillars/*.lproj/InfoPlist.strings")}
        self.assertEqual(names, {language: RECORD["names"]["app"][language] for language in ios["languages"]})


if __name__ == "__main__":
    unittest.main()
