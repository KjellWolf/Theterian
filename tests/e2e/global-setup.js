const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('@playwright/test');

module.exports = async config => {
  const baseURL = config.projects[0].use.baseURL;
  const browser = await chromium.launch({
    ...(process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {}),
    headless: true
  });
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  const cookiePath = path.join(__dirname, '../../tmp/e2e-session-cookie');
  let cookieValue = '';
  for (let attempt = 0; attempt < 240 && !cookieValue; attempt++) {
    if (fs.existsSync(cookiePath)) {
      const fields = fs.readFileSync(cookiePath, 'utf8').split('\n').map(value => value.split('\t')).find(value => value[5] === '__Host-thetherian-session');
      cookieValue = fields?.[6] || '';
    }
    if (!cookieValue) await new Promise(resolve => setTimeout(resolve, 500));
  }
  if (!cookieValue) {
    throw new Error(`E2E server did not create an authenticated session cookie: ${fs.existsSync(cookiePath) ? fs.readFileSync(cookiePath, 'utf8') : 'cookie file missing'}`);
  }
  await context.addCookies([{ name: '__Host-thetherian-session', value: cookieValue, domain: '127.0.0.1', path: '/', secure: true, httpOnly: true }]);
  const statePath = path.join(__dirname, '../../tmp/e2e-storage-state.json');
  fs.writeFileSync(statePath, JSON.stringify(await context.storageState()));
  await browser.close();
};
