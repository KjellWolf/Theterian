const { test, expect } = require('@playwright/test');
const fs = require('node:fs');
const path = require('node:path');

const layout = fs.readFileSync(path.join(__dirname, '../../internal/http/ui/templates/layout.html'), 'utf8');
const adapter = layout.match(/<script>\s*(\(\(\) => \{\s*const nativeFetch[\s\S]*?\}\)\(\);)\s*<\/script>/)[1];
const browserAuth = fs.readFileSync(path.join(__dirname, '../../internal/auth/browser.go'), 'utf8');
const authReferrerPolicy = browserAuth.match(/response\.Header\(\)\.Set\("Referrer-Policy", "([^"]+)"\)/)[1];

test('authentication form submits its real origin', async ({ page }) => {
  let origin;
  await page.route('https://admin.example/**', async route => {
    if (route.request().method() === 'POST') {
      origin = route.request().headers().origin;
      await route.fulfill({ status: 200, body: 'submitted' });
    } else {
      await route.fulfill({ contentType: 'text/html', headers: { 'Referrer-Policy': authReferrerPolicy }, body: '<form method="post"><button type="submit">Submit</button></form>' });
    }
  });
  await page.goto('https://admin.example/');
  await page.getByRole('button', { name: 'Submit' }).click();
  expect(origin).toBe('https://admin.example');
});

test('fetch attaches the session CSRF token only to same-origin requests', async ({ page }) => {
  const requests = [];
  await page.route('https://admin.example/**', async route => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.pathname === '/') {
      await route.fulfill({ contentType: 'text/html', body: `<button id="auth-logout" hidden>Sign out</button><script>${adapter}</script>` });
    } else if (url.pathname === '/_auth/csrf') {
      await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ token: 'session-token' }) });
    } else {
      requests.push({ path: url.pathname, method: request.method(), headers: request.headers(), body: request.postData() });
      await route.fulfill({ status: url.pathname === '/_auth/logout' ? 500 : 204 });
    }
  });
  await page.route('https://other.example/**', async route => {
    const request = route.request();
    requests.push({ path: '/external', method: request.method(), headers: request.headers() });
    await route.fulfill({ status: 204, headers: { 'Access-Control-Allow-Origin': 'https://admin.example' } });
  });
  await page.goto('https://admin.example/');
  await expect(page.locator('#auth-logout')).toBeVisible();
  await page.evaluate(async () => {
    await fetch('/read');
    await fetch('/write', { method: 'POST', headers: { 'Content-Type': 'text/plain', 'X-Existing': 'kept' }, body: 'payload' });
    await fetch(new Request('/delete', { method: 'DELETE', headers: { 'X-Existing': 'request' } }));
    await fetch('https://other.example/external', { method: 'POST' });
  });
  expect(requests.find(request => request.path === '/read').headers['x-csrf-token']).toBe('session-token');
  expect(requests.find(request => request.path === '/write')).toMatchObject({ method: 'POST', body: 'payload', headers: { 'x-csrf-token': 'session-token', 'x-existing': 'kept' } });
  expect(requests.find(request => request.path === '/delete')).toMatchObject({ method: 'DELETE', headers: { 'x-csrf-token': 'session-token', 'x-existing': 'request' } });
  expect(requests.find(request => request.path === '/external').headers['x-csrf-token']).toBeUndefined();
  await page.locator('#auth-logout').click();
  await expect.poll(() => requests.find(request => request.path === '/_auth/logout')?.headers['x-csrf-token']).toBe('session-token');
});

test('fetch remains compatible when browser authentication is not installed', async ({ page }) => {
  const requests = [];
  await page.route('https://admin.example/**', async route => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.pathname === '/') {
      await route.fulfill({ contentType: 'text/html', body: `<button id="auth-logout" hidden>Sign out</button><script>${adapter}</script>` });
    } else if (url.pathname === '/_auth/csrf') {
      await route.fulfill({ status: 404 });
    } else {
      requests.push(request.headers());
      await route.fulfill({ status: 204 });
    }
  });
  await page.goto('https://admin.example/');
  await page.evaluate(() => fetch('/write', { method: 'POST' }));
  expect(requests[0]['x-csrf-token']).toBeUndefined();
  await expect(page.locator('#auth-logout')).toBeHidden();
});

test('fetch fails closed when the CSRF endpoint is unavailable', async ({ page }) => {
  let writes = 0;
  await page.route('https://admin.example/**', async route => {
    const url = new URL(route.request().url());
    if (url.pathname === '/') {
      await route.fulfill({ contentType: 'text/html', body: `<button id="auth-logout" hidden>Sign out</button><script>${adapter}</script>` });
    } else if (url.pathname === '/_auth/csrf') {
      await route.fulfill({ status: 500 });
    } else {
      writes++;
      await route.fulfill({ status: 204 });
    }
  });
  await page.goto('https://admin.example/');
  expect(await page.evaluate(() => fetch('/write', { method: 'POST' }).then(() => false, () => true))).toBe(true);
  expect(writes).toBe(0);
});