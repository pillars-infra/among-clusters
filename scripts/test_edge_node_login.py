"""With sign-in on, the relay knows both providers and can reach nothing private."""
import sys

import yaml

objects = {doc["kind"]: doc for doc in yaml.safe_load_all(open(sys.argv[1])) if doc}
relay = objects["Deployment"]["spec"]["template"]["spec"]["containers"][0]
for arg in ("--login-issuer=https://idp.example", "--login-client-id=a",
            "--login-backup-issuer=https://backup.example/auth/v1", "--login-backup-client-id=b",
            "--account-computers=3", "--site=https://site.example/my/"):
    assert arg in relay["args"], arg
secrets = {env["name"]: env["valueFrom"]["secretKeyRef"] for env in relay["env"]}
assert secrets == {"NODE_RELAY_LOGIN_SECRET": {"name": "login", "key": "login"},
                   "NODE_RELAY_LOGIN_BACKUP_SECRET": {"name": "login", "key": "login-backup"}}
names, web = objects["NetworkPolicy"]["spec"]["egress"]
assert {port["port"] for port in names["ports"]} == {53}
assert web["ports"] == [{"protocol": "TCP", "port": 443}]
blocked = {cidr for to in web["to"] for cidr in to["ipBlock"]["except"]}
assert {"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "fc00::/7"} <= blocked
print("sign-in settings are complete")
