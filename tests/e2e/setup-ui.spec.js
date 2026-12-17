const { test, expect } = require('@playwright/test');
const fs = require('node:fs');
const path = require('node:path');

const layout = fs.readFileSync(path.join(__dirname, '../../internal/http/ui/templates/layout.html'), 'utf8');
const setup = layout.match(/<script>\s*(\(async \(\) => \{\s*const response = await fetch\('\/api\/settings\/server'\);[\s\S]*?\}\)\(\)\.catch\(\(\) => \{\}\);)\s*<\/script>/)[1];
const html = `<dialog id="setup-dialog"><form id="setup-form"><input id="setup-address"><input id="setup-language"><input id="setup-timezone"><p id="setup-feedback"></p><button>Save</button></form></dialog><script>const i18n = {code: 'en_US'}; ${setup}</script>`;

test('reloads setup settings after another request completes setup', async ({ page }) => {
  let completed = false;
  await page.route('https://admin.example/**', route => {
    const pathname = new URL(route.request().url()).pathname;
    if (pathname === '/') return route.fulfill({ contentType: 'text/html', body: html });
    if (pathname === '/api/settings/server') return route.fulfill({ json: { setup_completed: String(completed), server_address: 'server.example.com', language: 'en_US', timezone: 'UTC' } });
    if (pathname === '/api/setup') {
      completed = true;
      return route.fulfill({ status: 409, body: 'setup already completed' });
    }
    return route.fulfill({ status: 404 });
  });
  await page.goto('https://admin.example/');
  await expect(page.locator('#setup-dialog')).toBeVisible();
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.locator('#setup-dialog')).toBeHidden();
  expect(completed).toBe(true);
});