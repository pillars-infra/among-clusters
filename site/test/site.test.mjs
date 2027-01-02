// Two networks that know nothing of each other, each with an identity service of
// its own, and one website of plain files. Uses the real programs and a browser.
//   go build -o BIN ./cmd/node ./cmd/node-relay && cd site/test && npm ci && BIN=... npm test
import assert from 'node:assert/strict';
import { spawn, execFileSync } from 'node:child_process';
import { once } from 'node:events';
import { mkdtempSync, readFileSync, readdirSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { extname, join, resolve } from 'node:path';
import { test } from 'node:test';
import { chromium } from 'playwright-core';
import Provider from 'oidc-provider';

const root = resolve(import.meta.dirname, '../..'), bin = resolve(process.env.BIN || root);
const work = mkdtempSync(join(tmpdir(), 'pillars-site-'));
const running = [];
const shots = process.env.SHOTS;

async function listen(handler, port) {
  const server = createServer(handler).listen(port, 'localhost');
  await once(server, 'listening');
  running.push(() => { server.closeAllConnections(); server.close(); });
}

// An identity service of somebody's own. thin: it gives the email address only when asked
// for it with the access token, as the protocol allows.
async function identityService(port, callback, people, thin) {
  const provider = new Provider(`http://localhost:${port}`, {
    clients: [{ client_id: 'my-relay', client_secret: 'kept-by-the-relay', redirect_uris: [callback] }],
    claims: { openid: ['sub'], email: ['email', 'email_verified'] },
    conformIdTokenClaims: thin,
    findAccount: (_, id) => people[id] && { accountId: id, claims: () => ({ sub: id, email: people[id], email_verified: true }) },
  });
  await listen(provider.callback(), port);
}

async function network(name, ports, issuer, options) {
  const address = `http://login.localhost:${ports.pages}`;
  const child = spawn(join(bin, 'node-relay'), ['serve', '--state', join(work, name), '--trust-domain', `${name}.example`, '--listen', `127.0.0.1:${ports.edge}`,
    '--public-endpoint', `127.0.0.1:${ports.edge}`, '--visitors', `127.0.0.1:${ports.pages}`, '--visitors-url', `http://*.localhost:${ports.pages}`,
    '--login-issuer', issuer, '--login-client-id', 'my-relay', '--account-computers', '2', ...options], { env: { ...process.env, NODE_RELAY_LOGIN_SECRET: 'kept-by-the-relay' }, stdio: ['ignore', 'inherit', 'inherit'] });
  running.push(() => child.kill());
  for (let i = 0; ; i++) {
    if (await fetch(`http://127.0.0.1:${ports.pages}/`).then(() => true, () => false)) return address;
    if (i > 100) throw new Error(`${name} did not start`);
    await new Promise((done) => setTimeout(done, 100));
  }
}

async function authenticate(page, person) {
  await page.locator('input[name=login]').fill(person);
  await page.locator('input[name=password]').fill('any');
  await page.getByRole('button', { name: 'Sign-in' }).click();
  await page.getByRole('button', { name: 'Continue' }).click();
}

// connect runs the real program of a computer and enters its code in a browser.
async function connect(browser, address, person) {
  const home = mkdtempSync(join(work, 'home-'));
  const child = spawn(join(bin, 'node'), ['login', '--code', '--network', address], { env: { ...process.env, HOME: home, XDG_CONFIG_HOME: home } });
  let said = '';
  const ended = once(child, 'exit');
  for (const stream of [child.stdout, child.stderr]) stream.on('data', (data) => { said += data; });
  for (let i = 0; !/[A-Z]{4}-[A-Z]{4}/.test(said); i++) {
    if (i > 100) throw new Error(`no code: ${said}`);
    await new Promise((done) => setTimeout(done, 100));
  }
  const context = await browser.newContext(), page = await context.newPage();
  await page.goto(address);
  await page.locator('input[name=code]').fill(said.match(/[A-Z]{4}-[A-Z]{4}/)[0]);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'It is mine, sign in' }).click();
  await authenticate(page, person);
  const [code] = await ended;
  assert.equal(code, 0, said);
  await context.close();
  return said.match(/linux-[a-z2-7]{8}/)[0];
}

test('one website, any identity service, only your own computers', async (t) => {
  t.after(() => { running.reverse().forEach((stop) => stop()); rmSync(work, { recursive: true, force: true }); });
  const website = 'http://localhost:4190/my/', requests = [];
  execFileSync(join(root, 'scripts/site.sh'), [join(work, 'site/my')]);
  const index = readFileSync(join(work, 'site/my/index.html'), 'utf8');
  for (const [, file] of index.matchAll(/(?:src|href)="(?!data:)([^"]+)"/g)) assert.match(file, /^[a-z]+\.(js|css)\?v=\d+$/);
  const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css' };
  const pages = new Map(readdirSync(join(work, 'site/my')).map((name) => [`/my/${name}`, { type: types[extname(name)], body: readFileSync(join(work, 'site/my', name)) }]));
  pages.set('/my/', pages.get('/my/index.html'));
  // The same page, published by somebody who offers the first network.
  const offer = pages.get('/my/').body.toString().replace('name="pillars-network" content=""', 'name="pillars-network" content="http://login.localhost:4181"').replace('name="pillars-download" content=""', 'name="pillars-download" content="/download"');
  pages.set('/offer/', { type: 'text/html', body: offer.replaceAll(/(src|href)="(?=[a-z]+\.)/g, '$1="/my/') });
  // Any other page of the same website: it only loads session.js.
  pages.set('/news', { type: 'text/html', body: '<!doctype html><p id="who"></p><button>Leave</button><script src="/my/session.js"></script><script>const show = (s) => { who.textContent = s ? s.account : "nobody"; }; PillarsSession.ready.then(() => show(PillarsSession.get())); PillarsSession.watch(show); document.querySelector("button").onclick = async () => { window.left = await PillarsSession.signOut(); };</script>' });
  await listen((request, response) => {
    requests.push(request.url);
    const page = pages.get(request.url.split('?')[0]);
    if (!page) return response.writeHead(404).end();
    response.setHeader('Content-Type', page.type);
    response.end(page.body);
  }, 4190);
  await identityService(4191, 'http://login.localhost:4181/.pillars/callback', { ann: 'ann@example.com', bob: 'bob@example.com', eve: 'eve@example.com' }, false);
  // The same email address at another service is another person.
  await identityService(4192, 'http://login.localhost:4182/.pillars/callback', { mallory: 'ann@example.com' }, true);
  const first = await network('first', { edge: 4171, pages: 4181 }, 'http://localhost:4191', ['--site', website, '--site', 'http://localhost:4190/offer/']);
  const second = await network('second', { edge: 4172, pages: 4182 }, 'http://localhost:4192', ['--site', website, '--site', 'http://localhost:4190/offer/']);
  const closed = await network('closed', { edge: 4173, pages: 4183 }, 'http://localhost:4191', []);

  const browser = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : { channel: 'chrome' });
  running.push(() => browser.close());
  const annsComputer = await connect(browser, first, 'ann');
  const bobsComputer = await connect(browser, first, 'bob');
  const otherComputer = await connect(browser, second, 'mallory');

  const open = async (hash = '') => {
    const context = await browser.newContext({ deviceScaleFactor: 2, viewport: { width: 900, height: 640 } }), page = await context.newPage();
    page.on('pageerror', (error) => assert.fail(error));
    await page.goto(website + hash);
    return page;
  };
  const signIn = async (address, person) => {
    const page = await open();
    await page.getByLabel('Sign-in address of your network').fill(address);
    if (shots && person === 'ann') await page.screenshot({ path: join(shots, 'signed-out.png') });
    await page.getByRole('button', { name: 'Sign in with this network' }).click();
    await authenticate(page, person);
    await page.waitForURL(website);
    return page;
  };
  const seen = async (page, here, others) => {
    await page.getByRole('heading', { name: here }).waitFor();
    for (const other of others) assert.equal(await page.getByText(other).count(), 0, `${other} is visible`);
  };

  const ann = await signIn(first, 'ann');
  await seen(ann, annsComputer, [bobsComputer, otherComputer]);
  if (shots) await ann.screenshot({ path: join(shots, 'signed-in.png') });
  await seen(await signIn(second, 'mallory'), otherComputer, [annsComputer, bobsComputer]);

  await t.test('the website learns nothing and keeps nothing', async () => {
    assert.ok(requests.every((url) => /^\/(news|offer\/|my\/([a-z]+\.(js|css)(\?v=\d+)?)?)$/.test(url)), requests.join());
    // Cookies do not tell ports apart: names with _ belong to the identity service.
    assert.deepEqual((await ann.context().cookies(website)).filter(({ name }) => !name.startsWith('_')), []);
    assert.deepEqual(await ann.evaluate(() => Object.keys(localStorage).sort()), ['pillars-language', 'pillars-network']);
    await ann.reload();
    await seen(ann, annsComputer, []);
  });

  await t.test('a website can ask what passes at the own computers, and draw it in a place that stays', async () => {
    const live = await ann.evaluate(() => Pillars.site.call('live'));
    assert.deepEqual(live.computers.map(({ name, online }) => [name, online]), [[annsComputer, false]]);
    await ann.evaluate(() => { Pillars.site.stage.hidden = false; Pillars.site.stage.append('drawn by the website'); });
    await ann.getByRole('button', { name: '中文' }).click();
    await ann.getByText('drawn by the website').waitFor();
    await ann.getByRole('button', { name: 'English' }).click();
    await seen(ann, annsComputer, []);
  });

  await t.test('a session of one network is refused by another', async () => {
    const secret = await ann.evaluate(() => JSON.parse(sessionStorage.getItem('pillars-session')).secret);
    const status = (address) => ann.evaluate(async ([to, bearer]) => (await fetch(`${to}/.pillars/mine/state`, { method: 'POST', body: '{}', headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${bearer}` } })).status, [address, secret]);
    assert.equal(await status(first), 200);
    assert.equal(await status(second), 401);
  });

  await t.test('an answer of another network is not accepted', async () => {
    const page = await open();
    await page.evaluate((to) => sessionStorage.setItem('pillars-attempt', JSON.stringify({ network: to, state: 's', verifier: 'v' })), first);
    await page.goto('about:blank');
    await page.goto(`${website}#${new URLSearchParams({ state: 's', code: 'c', network: second })}`);
    await page.getByRole('heading', { name: 'Sign-in did not finish' }).waitFor();
  });

  await t.test('a network that does not allow the website says so', async () => {
    const page = await open(`#network=${encodeURIComponent(closed)}`);
    assert.equal(await page.getByLabel('Sign-in address of your network').inputValue(), closed);
    await page.getByRole('button', { name: 'Sign in with this network' }).click();
    await page.getByText(`--site ${website}`).waitFor();
  });

  await t.test('a website can offer a network, and people with one of their own still use that', async () => {
    const offerPage = 'http://localhost:4190/offer/';
    const page = await (await browser.newContext({ deviceScaleFactor: 2, viewport: { width: 900, height: 760 } })).newPage();
    page.on('pageerror', (error) => assert.fail(error));
    await page.goto(offerPage);
    const address = page.getByLabel('Sign-in address of your network');
    await page.getByRole('button', { name: 'Sign in to the public network' }).waitFor();
    assert.equal(await address.isVisible(), false);
    if (shots) await page.screenshot({ path: join(shots, 'offer.png') });
    await page.getByRole('button', { name: 'Sign in to the public network' }).click();
    await authenticate(page, 'eve');
    await page.waitForURL(offerPage);
    // Somebody new learns what to do next.
    await page.getByRole('heading', { name: 'Connect your first computer' }).waitFor();
    assert.equal(await page.getByRole('link', { name: 'Download' }).getAttribute('href'), '/download');
    await page.getByText('(eve@example.com)').waitFor();
    if (shots) await page.screenshot({ path: join(shots, 'first-computer.png') });
    await page.getByRole('button', { name: 'Sign out' }).click();
    await page.getByRole('button', { name: 'Sign in to the public network' }).waitFor();
    assert.equal(await address.isVisible(), false);
    await page.getByText('Use my own network').click();
    if (shots) await page.screenshot({ path: join(shots, 'own.png') });
    await address.fill(closed);
    await page.getByRole('button', { name: 'Sign in with this network' }).click();
    await page.getByText('does not allow this website yet').waitFor();
    assert.equal(await address.inputValue(), closed);
    // A link with an address opens the part it is for.
    await page.goto('about:blank');
    await page.goto(`${offerPage}#network=${encodeURIComponent(second)}`);
    assert.equal(await address.inputValue(), second);
    await page.getByRole('button', { name: 'Sign in with this network' }).click();
    await page.waitForURL('http://localhost:4192/**');
  });

  const nobody = async (page) => {
    await page.getByLabel('Sign-in address of your network').waitFor();
    assert.equal(await page.getByText(annsComputer).count(), 0);
    assert.equal(await page.evaluate(() => sessionStorage.getItem('pillars-session')), null);
  };
  const who = (page, text) => page.locator('#who', { hasText: text }).waitFor();

  await t.test('every page and every tab knows who is signed in, and signing out on one ends it on all', async () => {
    const mine = await signIn(first, 'ann'), context = mine.context();
    await seen(mine, annsComputer, []);
    const tab = await context.newPage(), news = await context.newPage();
    await tab.goto(website);
    await seen(tab, annsComputer, []);
    await news.goto('http://localhost:4190/news');
    await who(news, 'ann@example.com');
    // This tab goes on to another page, and comes back with the back button below.
    await tab.goto('http://localhost:4190/news');
    await who(tab, 'ann@example.com');
    const secret = await news.evaluate(() => PillarsSession.get().secret);
    await news.getByRole('button', { name: 'Leave' }).click();
    for (const page of [news, tab]) await who(page, 'nobody');
    await nobody(mine);
    await tab.goBack();
    await nobody(tab);
    await mine.reload();
    await nobody(mine);
    const late = await context.newPage();
    await late.goto(website);
    await nobody(late);
    await news.waitForFunction(() => window.left);
    assert.equal(await news.evaluate(() => window.left.told), true);
    assert.equal(await news.evaluate(async ([to, bearer]) => (await fetch(`${to}/.pillars/mine/state`, { method: 'POST', body: '{}', headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${bearer}` } })).status, [first, secret]), 401);
    // A session that somebody put back by hand, as a duplicated tab would.
    await late.evaluate((bearer) => sessionStorage.setItem('pillars-session', JSON.stringify({ network: 'http://login.localhost:4181', secret: bearer, since: 1, expiresAt: '2999-01-01T00:00:00Z' })), secret);
    await late.reload();
    await nobody(late);
  });

  await t.test('closing the last tab forgets the session', async () => {
    const mine = await signIn(first, 'ann'), context = mine.context();
    await seen(mine, annsComputer, []);
    await mine.close();
    const page = await context.newPage();
    await page.goto(website);
    await nobody(page);
  });

  await t.test('signing out works here while the network does not answer, and says so', async () => {
    const mine = await signIn(first, 'ann');
    await seen(mine, annsComputer, []);
    await mine.context().route(`${first}/**`, (route) => route.abort());
    await mine.getByRole('button', { name: 'Sign out' }).click();
    await mine.getByText('the network did not answer').waitFor();
    await nobody(mine);
  });

  await t.test('signing out ends the session at the network, and offers to leave the identity service', async () => {
    const secret = await ann.evaluate(() => JSON.parse(sessionStorage.getItem('pillars-session')).secret);
    await ann.getByRole('button', { name: 'Sign out' }).click();
    await ann.getByText('The session has ended in every tab.').waitFor();
    await nobody(ann);
    if (shots) await ann.screenshot({ path: join(shots, 'left.png') });
    const status = await ann.evaluate(async ([to, bearer]) => (await fetch(`${to}/.pillars/mine/state`, { method: 'POST', body: '{}', headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${bearer}` } })).status, [first, secret]);
    assert.equal(status, 401);
    await ann.getByRole('link', { name: 'Sign out there too' }).click();
    await ann.waitForURL('http://localhost:4191/session/end?client_id=my-relay');
    await ann.getByRole('button', { name: 'Yes, sign me out' }).click();
    await ann.waitForURL('http://localhost:4191/session/end/success*');
  });
});
