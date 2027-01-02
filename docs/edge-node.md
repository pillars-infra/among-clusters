# Edge nodes: connect a computer that is not a cluster

An edge node is somebody's Mac, Windows or Linux computer. It dials out to a relay
in your network, so it works behind NAT without a public address, router changes or
administrator rights. People in your network can then use a service on it, such as
a web page under development.

Status: first version. The Hub, Agent and Gateway do not use it.

## What has to happen before traffic flows

1. The operator creates a one-time, time-limited invitation for a named computer.
2. The computer creates its own key and joins. It can now reach nothing in the
   network, and nothing on it can be reached.
3. The computer's owner names a service: `among-node share web 3000`.
4. The operator reviews that exact address and approves it for a limited time.

Either side can stop at any time, and open connections are cut. If the owner points
the share at another address, the approval no longer applies.

```sh
# Network side
node-relay serve --trust-domain network.example --public-endpoint relay.example:8444
node-relay invite --node alice-mac --for 24h
node-relay nodes
node-relay approve --node alice-mac --share web --target 127.0.0.1:3000 --for 24h
node-relay withdraw --node alice-mac --share web
node-relay revoke --node alice-mac

# On the computer
among-node join amn1....
among-node up            # keep running
among-node share web 3000
among-node status
```

### Install and stay connected

```sh
curl -fsSL https://raw.githubusercontent.com/pillars-infra/among-clusters/main/scripts/install-node.sh | sh
among-node login
among-node service on    # connects in the background, also after a restart
```

The installer is for Linux and macOS. It checks the download against `SHA256SUMS`, needs no
administrator rights and updates when it runs again. The service is a systemd or launchd
service of the user; for root, of the whole machine. It respects `among-node stop`, also after
a restart, and gives way when the desktop app connects. `among-node service off` removes it,
and so does `leave`.

In a terminal, commands print text in Chinese or English. Programs that read the output get
JSON; `--json` prints it in a terminal too.

The endpoint may be an IP address: the invitation carries the relay's own CA, so no
domain or public certificate is involved.

## Web pages for named people

A port that is open to the network suits programs. For a web page there is a second
kind of approval, `people`: each person gets a personal link and opens it in a
browser, with nothing to install.

```sh
node-relay serve --trust-domain network.example --public-endpoint relay.example:8444 \
  --console 127.0.0.1:8445 --visitors 127.0.0.1:8447
node-relay signin --name Neo       # prints a one-time link to the operator console
among-node panel                   # the owner's page, on the computer itself
```

| Page | Who | What for |
| --- | --- | --- |
| Console | Operators | Invite computers, approve, give out and take back links, see requests and history, pause everything |
| Visitor page | People with a link | Says who invited them, then shows the shared page, or why it is not available |
| Panel | The computer's owner | Join, share, see who is watching, stop |

Both services are off unless `serve` names an address for them. The defaults work on
one computer without a domain or certificate, because browsers resolve
`*.localhost` themselves. To let people elsewhere open pages, put a proxy with HTTPS
in front ([in Kubernetes](#give-shared-pages-a-public-address)):

- `--visitors-url https://*.share.example` needs a wildcard DNS name and certificate.
  The proxy must pass the original `Host` header and WebSockets on. Use a name that
  carries nothing else.
- `--console-url https://console.example` is only needed if operators cannot use a
  port forward. Do not place it under the visitors' name.

In Kubernetes, `kubectl -n edge-node port-forward deploy/relay 8445 8447` reaches both
without exposing anything.

To try it with something harmless, run `node examples/share-demo/server.mjs` and share
port 4321: a small page that shows live data from the computer.

How links and pages behave:

- A link works in the first browser that opens it. Its secret is after the `#`, so
  chat previews and link scanners neither see nor spend it. A new device needs a new
  link (`relink-visitor`).
- Taking back one link cuts that person's open requests and nobody else's.
  Withdrawal, the end of the approval, a changed address, `pause` and the owner's own
  stop cut everybody. Extending an approval keeps the list of people; a new approval
  after one has ended starts with an empty list.
- The local program receives the request as if it came from `localhost`, so
  development servers work without changing their settings. It gets the visitor's name,
  percent-encoded, in `X-Pillars-Visitor`; it never gets the link or the session.
- Joins, approvals, links and visits are kept in `activity.jsonl` in the state folder,
  about 4 MB at most. The last 100 requests of each page are kept in memory only.
  Visitors are told that they can be seen.

Limits of this first version:

- Only plain HTTP services on the computer. A local server that uses HTTPS itself can
  be shared as a network port only.
- With a personal link, a person is whoever opened it first, so send links privately or
  use [sign-in](#sign-in-with-a-company-account).
- Pages with absolute `http://localhost:3000` addresses in their content will not load
  those parts for others. Relative addresses work.
- What a visitor has already downloaded stays with them after access ends.

## The Mac app

`Pillars.app` runs in the background and shows only in the menu bar: no window and no
Dock icon. Its menu [signs in](#connect-a-computer-by-signing-in) through your browser
or joins with an invitation code you copied, lists the services
running on this Mac so you can share one, shows who is viewing, and stops, disconnects
or leaves. A star lights up in its icon while someone is viewing.

Quitting stops sharing, and so does a crash, because the bundled `among-node app` ends
when the app does. The app opens no port. It uses the same identity and shares as the
command. Names are made from the program and port, such as `node-3000`; to pick another
name or share a device on your network, use the command.

Build it on a Mac with Go and Apple's command line tools. macOS 13 or later, Apple
silicon and Intel:

```sh
scripts/mac-app.sh 0.1.0 dist      # Pillars.app and a zip
```

The script opens the finished app once with an empty private folder and prints its menu. Without
`SIGN_IDENTITY` the app is signed for local use only, and another Mac refuses to open a
downloaded copy. For others, set `SIGN_IDENTITY` to a Developer ID certificate and
`NOTARY_PROFILE` to credentials saved with `xcrun notarytool store-credentials`.

The app's names in each language, and where each app is distributed, are in
[`apps/distribution.json`](../apps/distribution.json): on a Mac set to Chinese it is called 柱云.

## The iPhone app

Pillars for iPhone (柱云) does what the page [`/.pillars/mine`](#connect-a-computer-by-signing-in)
does, as an app: an owner sees their computers and who is watching, sends a personal link,
and stops access. It shares nothing from the phone, because iOS stops an app soon after the
screen locks, and it cannot offer a new service: that is decided on the computer.

It signs in at `/.pillars/mine/app` in the system's sign-in window. The network returns a
code that works once, for a minute, and only for the app that asked (PKCE). The app keeps
the session in the keychain of that iPhone, for 12 hours like a browser.

Build it on a Mac with Xcode 16 or later, for iOS 17 and later:

```sh
scripts/ios-app.sh pictures shots  # a picture of each screen, from a simulator
scripts/ios-app.sh 1.0.0 dist      # Pillars.ipa for TestFlight; its first lines say what it needs
```

## The Windows app

Pillars for Windows is an icon in the notification area with the same menu as on a Mac,
and no window. Windows may keep the icon behind the arrow next to the clock; opening
Pillars again also shows the menu. The colored logo carries a sign: a star while someone
is viewing, a plus before the computer has joined, an exclamation mark for a problem, and
no color when disconnected.

`Pillars-VERSION-setup.exe` installs for the current user without administrator rights.
It needs 64-bit Windows 10 or later, and also runs on Windows on Arm. It is not signed
yet, and releases leave it out until it is.

The connection runs inside the program, so nothing stays shared when it ends. The menu
is `internal/desktop`, which knows nothing about Windows; `cmd/pillars` shows it. Build
it on Linux or a Mac with Go and NSIS:

```sh
scripts/windows-app.sh 0.1.0 dist
```

## Release every platform

```sh
scripts/release.py 0.1.0-alpha.7 --dry-run       # the changes and the plan
scripts/release.py 0.1.0-alpha.7                 # everything
scripts/release.py 0.1.0-alpha.7 --only linux    # one platform
```

The command tests and builds main on GitHub, builds, signs and notarizes the Mac app on
the Mac it runs on, and then moves the downloads on pilrs.org. It never uses a hosted Mac:
started elsewhere, it releases the rest and says what is left. Run it again to go on after
a failure or to add the Mac app. The list `PLATFORMS` in it is where another platform goes.

## Connect a computer by signing in

`among-node login`, *Sign in* in the Mac app, or the panel opens the browser instead of
asking for an invitation code. It is for networks that anyone with an account may use:

```sh
node-relay serve ... --login-issuer https://idp.example --login-client-id ID --account-computers 3
among-node login --network https://login.share.example
among-node share web 3000
among-node link web              # a personal link for one person
among-node unlink web            # take every link back
```

It uses the provider and the return address of
[visitor sign-in](#sign-in-with-a-company-account). Without `--network` the command uses
the public network of Pillars.

No operator watches these computers, so their owners approve for themselves within limits:

- Joining shares nothing. The owner picks a service, then makes a link for each person.
- Only web pages, only by personal link unless the operator allows
  [public pages](#open-a-page-to-everyone), at most 10 people a page. A link lasts up to 7
  days. Ports of remote-control services are refused.
- An account belongs to the person, not the address: the relay remembers the provider and the
  `sub` it gives. If the provider hands an email address to somebody else, that person is refused.
  To let them in, run `block-account` and then `unblock-account`, which also removes the computers
  of the person before.
- The account needs a verified email address and may connect `--account-computers`
  computers; the relay takes 200 computers of this kind in all. Leaving frees the place.
- Names such as `mac-k3v9x2qa` are made by the relay, because they appear in addresses and
  a computer's own name often contains its owner's.
- `node-relay block-account --email ADDRESS` removes everything an account connected and
  keeps it out. Disabling the account at the provider does not disconnect its computers.
- There is no limit on traffic yet. Whoever can open accounts at the provider can use the
  relay's connection, so choose the provider and the number with that in mind.

At `/.pillars/mine` on the sign-in address, owners see the computers of their account, on a
phone or anywhere else. They can make links to services that a computer already offers, remove
a person, close a service and remove a lost computer. Offering something new is only possible
on the computer. A sign-in lasts 12 hours, or until the relay restarts.

Over SSH, and on Linux without a desktop, `login` shows a code instead; `--code` asks for one
anywhere. The owner opens the network's sign-in address on a phone or another computer and
enters it. A code lasts 10 minutes and works once. The page names the kind of computer and
warns against codes that somebody else sent, because that would connect their computer to the
person's account. Knowing the code is not enough to get the connection.

Otherwise the program opens a port on `127.0.0.1` while it waits for the browser, and only the
program that started can use the answer (PKCE). It never sees the password or a token of
the provider.

### See your computers on a website

A website can show owners the same as `/.pillars/mine`, for any network. It is a folder of
plain files: it has no accounts, keeps nothing about anyone and loads nothing from elsewhere.
Every visitor enters the sign-in address of their own network, and that network signs them in
with its own provider. A website can also offer one network to people who have none. pilrs.org/my/ is one copy. To publish your own:

```sh
tar -xzf my-pillars-site.tar.gz -C public/my                # from the release; or scripts/site.sh public/my
node-relay serve ... --site https://pillars.example.com/my/   # off unless you name a website
```

Repeat `--site` for more than one; in the Helm chart it is `pages.login.sites`. You can send
people `https://pillars.example.com/my/#network=login.share.example`, which fills in the address.

To offer a network, write its sign-in address into `index.html`. Signing in there becomes the
first button, and "Use my own network" stays below it. The second line, also optional, tells
people without a computer where your website keeps the programs:

```html
<meta name="pillars-network" content="https://login.share.example">
<meta name="pillars-download" content="/download">
```

- The provider needs no change. It knows only the relay's return address, never the website.
- The website gets a code that works once, for a minute, and only for the page that asked (PKCE).
  It swaps the code for a session of 12 hours. Open tabs of the website share it in memory and
  nothing of it is written to disk, so it ends with the last tab. The provider's tokens stay in
  the relay.
- Signing out ends the session in every tab and at the network. It leaves the provider alone and
  offers the provider's own sign-out page if it has one (`end_session_endpoint`).
- Every other page of the website can show the account and sign out too. Load `session.js` from
  this folder and use `PillarsSession.ready`, `get()`, `watch(changed)` and `signOut()`. Link to
  the page with `#lang=zh-CN&home=/zh-CN/` to pass on the language and the way back.
- The page leaves a place for a picture of the traffic, `Pillars.site.stage`, which stays hidden
  until a script of the website fills it. `Pillars.site.call("live")` gives the owner's own
  computers: packets sent and received since they connected, the round trip, and the last
  requests (time, service, visitor's name, status, duration). The relay counts this in memory
  while a computer is connected and never includes addresses, paths or content.
- A session works at one network, from one website. It can do what `/.pillars/mine` can, and
  nothing more.
- Whoever can change the files of a website you name, or whose scripts its pages load, can act for
  the people who sign in there. Do not load scripts from elsewhere while somebody is signed in.
  Name only websites you trust, or publish your own copy.

## Open a page to everyone

A shared web page can have one address that needs no link, for a demo or for a program
that calls an API:

```sh
node-relay allow-public --node NAME       # the operator, once for each computer
among-node publish web --for 24h          # its owner, or "Open to everyone" in the Mac app
among-node unpublish web
```

- It is off until the operator allows a computer, because anyone could use such an address
  for a fake sign-in page. `disallow-public` closes its public pages at once.
- It ends by itself, after 7 days at most. Personal links keep working after that.
- A browser first shows a notice that the page runs on somebody's own computer, once a day
  for each page. Programs that do not ask for HTML get the answer directly.
- Anyone can report the page from that notice, or later at `/.pillars/report` on its address.
  The report appears in the console's activity and in notifications; it does not close the page.
- The page gets no `X-Pillars-Visitor` header for these visitors. Whatever the page can do,
  anyone can do, so add a login of your own if it changes something.
- At most 50 requests by unnamed visitors run at the same time per page. Traffic is not
  limited otherwise.
- `allow-public` also lets the owner of an invited computer make personal links.

## See the state of the network

A computer can see how the network it joined is doing, with the identity it already has: no
`kubectl`, no cluster credentials. Use *Cloud network* in the Mac app or `among-node network`.

| Part | Product | Shows |
| --- | --- | --- |
| Network check | Advanced Fabric | Which nodes and services have fresh path evidence. The same objects are behind `fabricctl` |
| Cluster trust | AmongClusters | Whom the network trusts, whether both owners confirmed it and whether the two are connected |
| Public entrances | PublicEdge | Each entrance, and how many services answer there |

Missing, old or unreadable evidence is shown as unknown, never as healthy. It only reads. To
change trust, use `amongctl`, which previews first.

Anyone can connect a computer where sign-in is open, so no computer sees this until the
operator chooses it:

```sh
kubectl apply -f deploy/edge-node/network-view.yaml   # once; its first lines say what to fill in
node-relay allow-network --node alice-laptop
node-relay disallow-network --node alice-laptop
```

The relay faces the internet and gets no access to the cluster. A second pod without any open
port runs `node-relay watch`. It may read only the four resources above and writes a summary
into one ConfigMap every minute, which the relay reads as a file (`--network-file`). A summary
older than 5 minutes is not shown.

## Sign-in with a company account

Instead of a personal link, a visitor can be invited by email address. They open the
page's plain address and sign in with an OpenID Connect provider such as Google, Okta,
Keycloak or Dex, on as many as five browsers.

1. Register a web application at the provider with this one return address, whatever
   pages you share: `https://login.share.example/.pillars/callback`, where
   `share.example` is your `--visitors-url` without the `*`.
2. Start the relay with `--login-issuer https://idp.example --login-client-id ID` and
   the client secret in the environment variable `NODE_RELAY_LOGIN_SECRET`. Leave it out if
   the provider registered the relay as a public client.
3. Fill in the email address in the console, or use
   `node-relay invite-visitor --node alice-mac --share web --name "Li Lei" --email li.lei@example.com`.

- The relay reads the address from the ID token or, where that has none, from the userinfo
  endpoint. Access is given to the address, whoever holds it at the provider.
- The provider must state that the address is verified (`email_verified: true`). Some
  providers leave this out by default; those accounts are refused.
- A sign-in lasts 12 hours. Disabling an account at the provider therefore takes effect
  within that time; removing the person here takes effect at once.
- The operator sees attempts by people who are not on the list, with their address.
- The shared program gets the person's name, never the provider's answer or the session.
- Anyone who knows a page's address can see that it asks for sign-in.
- The relay needs outgoing HTTPS to the provider, which the supplied NetworkPolicy
  blocks. If the provider is down, only new sign-ins fail, unless there is a backup.

### A backup provider

A second provider keeps sign-in working while the first is down. Choose one that shares
nothing with the first: another operator, another cluster, another domain.

```sh
NODE_RELAY_LOGIN_SECRET=... NODE_RELAY_LOGIN_BACKUP_SECRET=... node-relay serve ... \
  --login-issuer https://idp.example --login-client-id ID \
  --login-backup-issuer https://PROJECT.supabase.co/auth/v1 --login-backup-client-id ID
```

- Its return address is `https://login.share.example/.pillars/callback/backup`.
- The relay checks the first provider when somebody signs in, at most every 15 seconds,
  and sends people to the backup while it does not answer. They return to the first
  provider by themselves once it does.
- A provider can answer while its login is broken. The sign-in page therefore also has a
  button for the backup.
- Both providers decide who owns an email address, so protect the backup like the first.
- Nothing is copied between them. To shut a person out, remove them in the relay, or
  disable the account at both providers.
- The history marks sign-ins that used the backup.

With the Helm chart, put both client secrets in a Secret with the keys `login` and
`login-backup`, and set `pages.login`:

```yaml
pages:
  login:
    issuer: https://idp.example
    clientID: ID
    backupIssuer: https://PROJECT.supabase.co/auth/v1
    backupClientID: ID
    existingSecret: relay-login
```

The return addresses then carry the chart's port, such as
`https://login.share.example:8449/.pillars/callback`. The relay may then open connections
to public addresses on port 443, because a NetworkPolicy cannot name a host. A provider at
a private address stays blocked.

### Supabase as a provider

A hosted Supabase project can be either provider. Supabase has no sign-in page for other
programs, so [deploy/supabase-login](../deploy/supabase-login) has one: three static files.

1. Use a paid project. Supabase pauses free projects after a week with little activity,
   which is what a backup normally looks like.
2. Under *JWT signing keys*, switch to an asymmetric key (ES256 or RS256). Without it
   Supabase issues no ID tokens.
3. Under *Sign In / Providers*, turn on GitHub or another provider that does not depend on
   the first one. Keep *Confirm email* on, or anybody could claim an invited address.
   A sign-in link by email needs no other provider: set `email: true` in `config.js`. The
   person opens the link in the browser that asked for it. Supabase's own mail service
   writes only to members of your Supabase organization, a few times an hour, so set up
   your own SMTP server for anybody else.
4. Fill in `config.js` with the project address and the publishable key, and host the
   folder over HTTPS outside the cluster of the first provider.
5. Set the project's *Site URL* to that address, turn on the *OAuth Server* with the page's
   path as authorization path, and register a confidential client with the return address
   above. Supabase accepts only `https` there, so it cannot be tried with `*.localhost`.
6. Start the relay with the issuer `https://PROJECT.supabase.co/auth/v1`, stop or block the
   first provider once, and sign in.

### Firebase as a provider

Firebase Authentication signs people in to its own apps only. It has no address where the
relay could send them. [deploy/firebase-login](../deploy/firebase-login) adds one: a small
Cloudflare Worker that is a standard OpenID Connect provider and signs people in with
Firebase's email link. It works without a mail server of your own.

1. In the Firebase console, under *Authentication*, turn on *Email/Password* and *Email link
   (passwordless sign-in)*. Add the Worker's host name under *Settings*, *Authorized domains*.
2. Fill in `wrangler.jsonc`: the Worker's address, the project ID and its web API key, the
   return address above, and who may sign in. Choose a random client secret and keep it out of
   that file:

   ```sh
   cd deploy/firebase-login
   npx wrangler deploy
   npx wrangler secret put CLIENT_SECRET
   ```

3. Start the relay with the Worker's address as issuer and the same secret, stop or block the
   first provider once, and sign in.

- Firebase sends 5 sign-in links a day for projects without a billing account. Fill in
  `ALLOWED`, or strangers can use them up. It also limits whom this provider can vouch for.
- People open the link in the browser that asked for it, within 15 minutes. The link leads
  through a Google address, which some networks block.
- The Worker makes its signing key on first use and keeps it in its Durable Object. Deleting
  that object replaces the key.
- Sign-in needs both Cloudflare and Firebase. If a page is reached through Cloudflare too, an
  outage there stops both.

## Networks that block UDP

Some offices and hotels let only web traffic out. With a fallback, computers there
connect by WebSocket instead, without any setting on the computer:

```sh
node-relay serve ... --public-endpoint relay.example:8444 \
  --public-endpoint https://relay.example/tunnel --fallback 127.0.0.1:8448
```

- Put your usual HTTPS proxy or ingress in front of `--fallback` and let it pass
  WebSockets on. Without a domain, `http://IP:PORT` works too: the traffic inside is
  encrypted and authenticated either way, and a proxy that opens the outer connection
  cannot read it. Networks that inspect traffic may allow only `https`.
- A computer tries the direct address first, and again after each lost connection.
- On the fallback it also looks for a direct connection: first after a minute, then less
  and less often, up to every half hour. It moves only after the direct connection
  answered five times in a row. Visits that are open at that moment finish on the
  fallback; new ones take the direct connection.
- If that direct connection breaks within ten minutes, the computer returns to the
  fallback and waits twice as long before it looks again.
- Moving needs this version on both the relay and the computer. With an older one on
  either side, a fallback connection stays in use until it breaks, as before.
- Computers behind a company proxy use `HTTPS_PROXY`, or `HTTP_PROXY` for an `http`
  address. They do not read the proxy from system settings.
- Computers that joined earlier learn the new address the next time they connect, if
  their version supports it. Older ones keep using UDP.
- It is slower on connections that lose packets, because both layers send again.

## Notifications

Set the environment variable `NODE_RELAY_NOTIFY_URL` to a webhook that accepts
Slack's `{"text": ...}` format, and the relay posts there when

- a computer asks to share something,
- an approval has a quarter of its time left (at most a day),
- a second browser tries to use somebody's link.

`--notify-language zh` switches the text to Chinese. Each message also carries the
event as JSON for other tools. The same event is sent at most once in ten minutes. A
chat service that is down never delays the relay: after three tries the message is
dropped and logged. The address usually contains a credential, so keep it in a Secret;
the relay does not log it. Messages never contain invitation codes or visitor links.

In Kubernetes, the supplied NetworkPolicy blocks all outgoing connections. Allow the
webhook's address before you turn this on.

## Run a relay in Kubernetes

[deploy/edge-node/relay.yaml](../deploy/edge-node/relay.yaml) runs one relay on one
node with a public address and opens one UDP port on it. Fill in `RELAY_NODE` and
`RELAY_ENDPOINT`, and check that the port is reachable from outside your network.

```sh
kubectl -n edge-node exec deploy/relay -- /node-relay invite --node alice-mac --for 24h
kubectl label namespace my-team edge-node.pillars.io/access=true   # who may use approved ports
kubectl -n edge-node scale deploy/relay --replicas=0               # switch everything off
```

An approved service is then at `relay.edge-node.svc:<port>`, only from labelled
namespaces.

### Install with Helm

[charts/edge-node](../charts/edge-node/values.yaml) installs the same relay with checked
values, with or without [visitor pages](#without-a-gateway).

```sh
helm install relay charts/edge-node --namespace edge-node --create-namespace \
  --set image.digest=sha256:... --set trustDomain=edge.example.com \
  --set machine.name=NODE --set machine.address=ADDRESS \
  --set pages.enabled=true --set pages.domain=share.example.com \
  --set pages.tls.clusterIssuer=ISSUER
```

Releases after `node-v0.1.0-alpha.1` carry this chart as `edge-node-VERSION.tgz`. It
already names its own image, so leave out `image.digest`. `delivery-manifest.json` in the
same release lists the image and the checksum of every file.

Image tags ending in `-relay` hold only the relay and download much faster. The
relay's register stays when the release is removed; delete its volume claim to forget
every computer.

### Give shared pages a public address

[deploy/edge-node/visitors.yaml](../deploy/edge-node/visitors.yaml) adds a wildcard
certificate, an HTTPS entrance and a route to the relay's page port.

1. Choose a domain that holds nothing else, such as `share.example.com`. Shared pages
   run other people's programs, and pages under one domain can set cookies for all of it.
2. Fill in the names at the top of the file and apply it. Add
   `--visitors=:8447` and `--visitors-url=https://*.share.example.com` to the relay's
   arguments. Leave `--console` on `127.0.0.1`.
3. Point `*.share.example.com` at the entrance. With
   [PublicEdge](https://github.com/pillars-infra/public-edge-manager), one
   registration covers every page and is withdrawn when the relay stops answering:

   ```sh
   edgectl service-register '*.share.example.com' --service share \
     --probe-host health.share.example.com --probe-path /.pillars/state
   ```

   Wildcards need a PublicEdge release after 0.8.21. Any other DNS service with a
   wildcard record works too, without the health check.
4. Open a personal link from a phone that is not on your network.

#### Without a Gateway

Use [deploy/edge-node/pages.yaml](../deploy/edge-node/pages.yaml) instead when no
Gateway is reachable from the internet, or when the one you have carries websites that
should not share an entrance with other people's programs. It runs a second relay with
its own register, an HTTPS proxy beside it, and one port on one machine: TCP for
visitors, UDP for computers.

1. Fill in the names at the top of the file. Check first that TCP and UDP 8449 on that
   machine are reachable from outside your network.
2. Apply it, then add one DNS record: `*.share.example.com` to the machine's address.
   Pages are at `https://NAME.share.example.com:8449`.
3. From outside, check that a name nobody approved shows no page, and that ports 8445,
   8447 and 8448 do not answer.

```sh
kubectl -n edge-node-pages exec deploy/relay -c relay -- /node-relay invite --node alice-mac
kubectl -n edge-node-pages scale deploy/relay --replicas=0   # switch every page off
```

Computers and approvals are not shared with the relay from `relay.yaml`. The port in
the address is the price of not sharing an entrance; networks that allow only port 443
cannot open these pages.

## Security model

- Both sides use TLS 1.3 over QUIC. A computer is identified by a key that never
  leaves it. The relay checks that key against its register on every connection, so
  removal does not wait for a certificate to expire.
- Every shared page has its own host name, so pages cannot read each other's cookies.
  Requests that another site makes with a visitor's session are refused.
- Console sessions last 12 hours and end when the relay restarts. The console and the
  panel answer only to their own address and only to requests from their own page.
- Link secrets are stored as hashes.
- The computer checks every incoming connection against its owner's list. A relay
  that was taken over still cannot reach a service that is not on it.
- Targets must be the computer itself or, with an explicit flag, a private network
  address. Public addresses are refused, so an edge node is never an internet exit.
- Remote-control ports such as SSH and remote desktop need an extra confirmation.
  This is a reminder based on the port number, not a guarantee.

Limits to plan for:

- A port approved for the network has no login. It listens on `127.0.0.1` unless `--publish-host`
  says otherwise; restrict who can reach that address, for example with a
  NetworkPolicy.
- The relay carries the traffic and can read it unless the service uses TLS itself.
- The address a computer reports is its own claim. Approving it means trusting that
  computer's owner to run the service they described.
- Without the [fallback](#networks-that-block-udp), computers need outgoing UDP.
- Only TCP services are carried.
- The state folder holds the relay's CA key and is written by one process. Keep it
  private and backed up, and run a single relay per folder. Losing it means every
  computer must be invited again.

## Why not an existing tunnel

| Option | Good at | Why it is not the default here |
| --- | --- | --- |
| [NetBird](https://github.com/netbirdio/netbird) | Joining whole networks, with mature clients | Self-hosting needs a public domain and TCP 80/443 plus UDP 3478, and brings its own identity and policy system. Prefer it if computers must reach entire networks |
| [frp](https://github.com/fatedier/frp) | Simple port forwarding | The client decides what to expose; an operator's approval of one exact service, with an end time, would still have to be built around it |
| Cloudflare Tunnel | Public web pages without a server, with login by email code | Traffic and policy move to a third party, and the computer's owner alone decides |
| Edge node | One named service, approved by both sides | Reuses the QUIC and mutual TLS approach of this project, but is new code that we maintain |

## Tests

`go test ./internal/edgenode` covers the approval and removal rules, links, sessions and
the pages' request handling.
`scripts/test-node-nat.sh` runs the real programs across a simulated home NAT, also
with all UDP blocked.
