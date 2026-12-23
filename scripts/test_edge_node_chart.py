"""The chart and the plain manifest must run the same thing."""
import sys

import yaml

FILL = {"SHARE_DOMAIN": "share.example.com", "ISSUER": "dns", "PAGES_NODE": "node-a", "PAGES_ADDRESS": "192.0.2.1"}


def load(path, fill=False):
    text = open(path).read()
    for name, value in FILL.items() if fill else ():
        text = text.replace(name, value)
    return {doc["kind"]: doc for doc in yaml.safe_load_all(text) if doc}


def containers(objects):
    result = objects["Deployment"]["spec"]["template"]["spec"]["containers"]
    return [{key: value for key, value in container.items() if key != "image"} for container in result]


def pod(objects):
    spec = objects["Deployment"]["spec"]["template"]["spec"]
    return {key: value for key, value in spec.items() if key not in ("containers", "volumes")}


chart, plain = load(sys.argv[1]), load(sys.argv[2], fill=True)
plain.pop("Namespace")
assert chart.keys() == plain.keys(), (chart.keys(), plain.keys())
assert chart["ConfigMap"]["data"] == plain["ConfigMap"]["data"], "proxy configuration differs"
assert containers(chart) == containers(plain), "containers differ"
assert pod(chart) == pod(plain), "pod settings differ"
for key in ("ingress", "egress", "policyTypes"):
    assert chart["NetworkPolicy"]["spec"][key] == plain["NetworkPolicy"]["spec"][key], "network policy differs"
print("chart and manifest agree")
