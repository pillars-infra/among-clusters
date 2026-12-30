"""The Hub and Agent charts work for anybody's cluster and name no particular customer."""
import pathlib
import re
import subprocess
import unittest

CHARTS = pathlib.Path(__file__).resolve().parents[1] / "charts"
DIGEST = "sha256:" + "a" * 64
# API groups and the label and annotation prefixes stay until they are migrated.
SCHEMA = re.compile(r"\b(?:peering|collaboration|networking|public)\.re8ch\.com\b")
CUSTOMER = re.compile(r"re8ch|r640|atlantic", re.I)
AGENT = {"clusterID": "a", "tenant": "a", "trustDomain": "a.example", "image.digest": DIGEST}
HUB = {"image.digest": DIGEST, "hostname": "hub.example.com", "gateway.name": "public",
       "certificate.issuer": "letsencrypt"}
FULL = {"managedAccess.enabled": "true", "ciliumPolicy.enabled": "true"}


def render(chart, values, *files):
    command = ["helm", "template", "test", str(CHARTS / chart)]
    for file in files:
        command += ["-f", str(file)]
    for key, value in values.items():
        command += ["--set", f"{key}={value}"]
    return subprocess.run(command, capture_output=True, text=True, timeout=30)


class NeutralCharts(unittest.TestCase):
    def rendered(self, *args):
        result = render(*args)
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout

    def neutral(self, name, text):
        for number, line in enumerate(text.splitlines(), 1):
            self.assertIsNone(CUSTOMER.search(SCHEMA.sub("", line)), f"{name}:{number}: {line.strip()}")

    def test_agent_needs_its_own_hub(self):
        result = render("among-clusters-agent", AGENT)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("hubEndpoint is required", result.stderr)

    def test_published_hub_needs_its_own_names(self):
        for key in ("hostname", "gateway.name", "certificate.issuer"):
            result = render("among-clusters-hub", {k: v for k, v in HUB.items() if k != key})
            self.assertNotEqual(result.returncode, 0, key)
            self.assertIn(f"{key} is required", result.stderr)

    def test_hub_without_publication_needs_no_names(self):
        text = self.rendered("among-clusters-hub", {"image.digest": DIGEST, "publication.enabled": "false"})
        self.assertNotIn("kind: HTTPRoute", text)

    def test_output_names_no_customer(self):
        self.neutral("hub", self.rendered("among-clusters-hub", {**HUB, **FULL}))
        self.neutral("agent", self.rendered(
            "among-clusters-agent", {**AGENT, "hubEndpoint": "https://hub.example.com"}))

    def test_values_and_examples_name_no_customer(self):
        examples = sorted((CHARTS / "among-clusters-agent/examples").glob("*.yaml"))
        self.assertTrue(examples)
        for path in [*CHARTS.glob("*/values.yaml"), *examples]:
            self.neutral(path.relative_to(CHARTS), path.read_text())
        for path in examples:
            self.rendered("among-clusters-agent", {}, path)

    def test_metrics_reader_can_be_changed(self):
        text = self.rendered("among-clusters-hub", {
            **HUB, **FULL, "metrics.namespace": "monitoring",
            r"metrics.podLabels.app\.kubernetes\.io/name": "prometheus"})
        self.assertEqual(text.count("prometheus"), 3)
        self.assertNotIn("vmagent", text)


if __name__ == "__main__":
    unittest.main()
