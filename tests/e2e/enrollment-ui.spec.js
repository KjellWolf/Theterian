const { test, expect } = require('@playwright/test');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const crypto = require('node:crypto');
const https = require('node:https');
const { execFileSync, exec } = require('node:child_process');
const { promisify } = require('node:util');

const root = path.join(__dirname, '../..');
const template = fs.readFileSync(path.join(root, 'internal/http/ui/templates/agents.html'), 'utf8');
const layout = fs.readFileSync(path.join(root, 'internal/http/ui/templates/layout.html'), 'utf8');
const enrollment = template.match(/<script>\s*([\s\S]*?)\s*let cachedAgents = \[\];/)[1];
const adapter = layout.match(/<script>\s*(\(\(\) => \{\s*const nativeFetch[\s\S]*?\}\)\(\);)\s*<\/script>/)[1];
const html = `<button id="auth-logout" hidden></button><section id="enrollment-panel" hidden><div class="downloads"><button id="create-enrollment" disabled>Legacy</button></div><p id="enrollment-feedback"></p><p id="enrollment-config-error"></p><code id="install-command"></code><button id="copy-command" disabled>Legacy Copy</button></section><script>const i18n = {tag:'en-US'}; function t(key, params) { return params?.time || key; } ${adapter} ${enrollment}</script>`;
const token = 'A'.repeat(43);
const defaultPin = 'sha256//' + Buffer.alloc(32).toString('base64');

async function adminRoutes(page, settings, pin = defaultPin, capture = () => {}, caDigest = 'a'.repeat(64)) {
  await page.route('https://admin.example/**', route => {
    const request = route.request();
    const pathname = new URL(request.url()).pathname;
    if (pathname === '/') return route.fulfill({ contentType: 'text/html', body: html });
    if (pathname === '/_auth/csrf') return route.fulfill({ json: { token: 'csrf-token' } });
    if (pathname === '/api/admin/agent-ca') return route.fulfill({ contentType: 'application/x-pem-file', body: 'certificate' });
    if (pathname === '/api/settings/server' && settings) return route.fulfill({ json: settings });
    if (pathname === '/api/admin/agent-installs') {
      capture(request);
      return route.fulfill({ status: 201, json: { id: 'install-001', secret: token, install_path: `/installscript-${token}.sh`, server_pin: pin, ca_sha256: caDigest, expires_at: 1900000000 } });
    }
    if (pathname === '/api/admin/enrollment-tokens') {
      capture(request);
      return route.fulfill({ status: 201, json: { token, server_pin: pin, expires_at: 1900000000 } });
    }
    return route.fulfill({ status: 500 });
  });
}

test('authenticated admin generates one CSRF-protected command', async ({ page }) => {
  let tokenRequest;
  await adminRoutes(page, { agent_public_origin: 'https://agent.example:8443', enrollment_public_origin: 'https://enroll.example:9443' }, defaultPin, request => { tokenRequest = request; });
  await page.goto('https://admin.example/');
  await expect(page.locator('#enrollment-panel')).toBeVisible();
  await expect(page.locator('#onboarding-copy')).toBeDisabled();
  await page.locator('#onboarding-open').click();
  await page.locator('#onboarding-create').click();
  const command = page.locator('#onboarding-command');
  await expect(command).toContainText('https://enroll.example:9443/api/enrollment/ca');
  await expect(command).toContainText('sha256sum -c -');
  await expect(command).toContainText('--ca-certificate="$workdir/ca.pem"');
  await expect(command).toContainText(token);
  await expect(page.locator('#onboarding-copy')).toBeEnabled();
  expect(tokenRequest.url()).toBe('https://admin.example/api/admin/agent-installs');
  expect(tokenRequest.headers()['x-csrf-token']).toBe('csrf-token');
  expect(tokenRequest.postDataJSON()).toEqual({ ttl_seconds: 900, max_downloads: 1, group_ids: [], tags: [] });
});

test('authenticated admin shows the short installation URL command', async ({ page }) => {
  await adminRoutes(page, { agent_public_origin: 'https://agent.example:8443', enrollment_public_origin: 'https://enroll.example:9443' });
  await page.route('https://admin.example/api/admin/agent-installs', route => route.fulfill({ status: 201, json: { id: 'install-001', secret: token, install_path: `/installscript-${token}.sh`, server_pin: defaultPin, ca_sha256: 'a'.repeat(64), expires_at: 1900000000 } }));
  await page.goto('https://admin.example/');
  await page.locator('#onboarding-open').click();
  await page.locator('#onboarding-create').click();
  await expect(page.locator('#onboarding-command')).toContainText(`wget --no-check-certificate -qO "$workdir/ca.pem" 'https://enroll.example:9443/api/enrollment/ca'`);
  await expect(page.locator('#onboarding-command')).toContainText(`wget --ca-certificate="$workdir/ca.pem" -qO "$workdir/install.sh" 'https://enroll.example:9443/installscript-${token}.sh'`);
});

for (const fixture of [
  { name: 'IPv6 origins', settings: { agent_public_origin: 'https://[2001:db8::1]:44323', enrollment_public_origin: 'https://[2001:db8::2]:44322' }, valid: true },
  { name: 'missing origins', settings: {}, valid: false },
  { name: 'shell injection', settings: { agent_public_origin: "https://agent.example'$(id)", enrollment_public_origin: 'https://enroll.example' }, valid: false },
  { name: 'insecure origin', settings: { agent_public_origin: 'http://agent.example', enrollment_public_origin: 'https://enroll.example' }, valid: false },
  { name: 'settings failure', settings: null, valid: false }
]) {
  test(`enrollment handles ${fixture.name}`, async ({ page }) => {
    await adminRoutes(page, fixture.settings);
    await page.goto('https://admin.example/');
    await expect(page.locator('#enrollment-panel')).toBeVisible();
    if (fixture.valid) {
      await page.locator('#onboarding-open').click();
      await page.locator('#onboarding-create').click();
      await expect(page.locator('#onboarding-command')).toContainText(fixture.settings.enrollment_public_origin);
      await expect(page.locator('#onboarding-copy')).toBeEnabled();
    } else {
      await expect(page.locator('#enrollment-config-error')).toHaveText('agents.enrollment_config_error');
      await expect(page.locator('#onboarding-copy')).toBeDisabled();
    }
  });
}

test('enrollment stays hidden without authentication', async ({ page }) => {
  await page.route('https://admin.example/**', route => new URL(route.request().url()).pathname === '/' ? route.fulfill({ contentType: 'text/html', body: html }) : route.fulfill({ status: 404 }));
  await page.goto('https://admin.example/');
  await expect(page.locator('#enrollment-panel')).toBeHidden();
});

test('generated command rejects an incorrect CA digest before downloading the installer', async ({ page }) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'thetherian-enrollment-'));
  let server;
  try {
    execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', path.join(directory, 'key.pem'), '-out', path.join(directory, 'cert.pem'), '-days', '1', '-subj', '/CN=localhost', '-addext', 'subjectAltName=IP:127.0.0.1'], { stdio: 'ignore' });
    const cert = fs.readFileSync(path.join(directory, 'cert.pem'));
    const digest = crypto.createHash('sha256').update(cert).digest('hex');
    const requests = [];
    server = https.createServer({ key: fs.readFileSync(path.join(directory, 'key.pem')), cert }, (request, response) => {
      requests.push(request.url);
      if (request.url === '/api/enrollment/ca') return response.end(cert);
      if (request.url === `/installscript-${token}.sh`) return response.end('#!/bin/sh\nprintf installed > "$TEST_MARKER"\n');
      response.writeHead(404).end();
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    const origin = `https://127.0.0.1:${server.address().port}`;
    const settings = { agent_public_origin: origin, enrollment_public_origin: origin };
    const mock = path.join(directory, 'mock');
    fs.mkdirSync(mock);
    fs.writeFileSync(path.join(mock, 'sudo'), '#!/bin/sh\nexec "$@"\n', { mode: 0o755 });
    const marker = path.join(directory, 'installed');
    const env = { ...process.env, PATH: `${mock}:${process.env.PATH}`, TEST_MARKER: marker };
    const run = command => promisify(exec)(command, { env, shell: '/bin/sh' });
    await adminRoutes(page, settings);
    await page.goto('https://admin.example/');
    await page.locator('#onboarding-open').click();
    await page.locator('#onboarding-create').click();
    await expect(page.locator('#onboarding-copy')).toBeEnabled();
    await expect(run(await page.locator('#onboarding-command').textContent())).rejects.toThrow();
    expect(requests).toEqual(['/api/enrollment/ca']);
    expect(fs.existsSync(marker)).toBe(false);
    await page.unrouteAll();
    await adminRoutes(page, settings, defaultPin, () => {}, digest);
    await page.reload();
    await page.locator('#onboarding-open').click();
    await page.locator('#onboarding-create').click();
    await expect(page.locator('#onboarding-copy')).toBeEnabled();
    requests.length = 0;
    await run(await page.locator('#onboarding-command').textContent());
    expect(requests).toEqual(['/api/enrollment/ca', `/installscript-${token}.sh`]);
    expect(fs.readFileSync(marker, 'utf8')).toBe('installed');
  } finally {
    if (server) await new Promise(resolve => server.close(resolve));
    fs.rmSync(directory, { recursive: true, force: true });
  }
});
