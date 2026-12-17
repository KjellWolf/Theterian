const { test, expect } = require('@playwright/test');

test('manages configuration versions and pins them in visual runbooks', async ({ page }) => {
  const versions = { 'site.conf': { 1: 'first version\n', 2: 'second version\n' } };
  const writes = [];
  const errors = [];
  let rendered;
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true' } }));
  await page.route('**/api/library/runbooks', route => route.fulfill({ json: [] }));
  await page.route('**/api/library/modules', route => route.fulfill({ json: [] }));
  await page.route('**/api/library/runbook/render', route => {
    rendered = route.request().postDataJSON();
    return route.fulfill({ json: { yaml: 'kind: Runbook\n' } });
  });
  await page.route('**/api/library/configs**', async route => {
    const url = new URL(route.request().url());
    const match = url.pathname.match(/^\/api\/library\/configs\/([^/]+)\/versions(?:\/(\d+))?$/);
    if (!match) {
      return route.fulfill({ json: Object.entries(versions).map(([name, entries]) => ({ name, version: Math.max(...Object.keys(entries).map(Number)), updated_at: 1700000000 })) });
    }
    const name = decodeURIComponent(match[1]);
    if (route.request().method() === 'POST') {
      const { content } = route.request().postDataJSON();
      writes.push({ name, content });
      versions[name] = versions[name] || {};
      const version = Math.max(0, ...Object.keys(versions[name]).map(Number)) + 1;
      versions[name][version] = content;
      return route.fulfill({ status: 201, json: { name, version, content } });
    }
    const version = Number(match[2]);
    const content = versions[name]?.[version];
    return content === undefined ? route.fulfill({ status: 404, body: 'config not found' }) : route.fulfill({ json: { name, version, content } });
  });

  await page.goto('/library');
  await page.getByRole('tab', { name: 'Configurations' }).click();
  await expect(page.locator('.config-warning')).toContainText('secrets');
  await page.locator('#config-list').getByRole('button', { name: 'Edit' }).click();
  await expect(page.locator('#config-content')).toHaveValue('second version\n');
  await expect(page.locator('#config-current-version')).toContainText('v2');
  await page.locator('#config-version').fill('1');
  await page.locator('#config-load').click();
  await expect(page.locator('#config-content')).toHaveValue('first version\n');
  await page.locator('#config-version').fill('0');
  await page.locator('#config-load').click();
  await expect(page.locator('#config-feedback')).toContainText('positive');
  await page.locator('#config-version').fill('99');
  await page.locator('#config-load').click();
  await expect(page.locator('#config-feedback')).toContainText('Configuration version not found');
  await expect(page.locator('#config-content')).toHaveValue('first version\n');
  await page.locator('#config-content').fill('third version\n');
  await page.locator('#config-save').click();
  await expect(page.locator('#config-current-version')).toContainText('v3');
  await expect(page.locator('#config-list')).toContainText('v3');
  expect(writes).toEqual([{ name: 'site.conf', content: 'third version\n' }]);

  await page.locator('[data-editor-mode="visual"]').click();
  await page.locator('[data-block*="config-deploy"]').click();
  const inspector = page.locator('#flow-inspector');
  await inspector.getByRole('combobox', { name: 'Configuration', exact: true }).selectOption('site.conf');
  await expect(inspector.getByLabel('Pinned configuration version')).toHaveValue('3');
  await inspector.getByLabel('Pinned configuration version').fill('1');
  await inspector.getByLabel('Destination path').fill('/etc/site.conf');
  await inspector.getByLabel('File mode').fill('0640');
  await inspector.getByLabel('Owner').fill('root');
  await inspector.getByLabel('Group').fill('www-data');
  await inspector.getByLabel('Validator').selectOption('nginx');
  await inspector.getByLabel('Service (optional)').fill('nginx');
  versions['site.conf'][4] = 'fourth version\n';
  versions['other.conf'] = { 1: 'other\n' };
  await page.evaluate(() => refreshConfigs());
  await expect(inspector.getByLabel('Pinned configuration version')).toHaveValue('1');
  await expect(inspector.getByRole('combobox', { name: 'Configuration', exact: true }).locator('option[value="other.conf"]')).toHaveCount(1);

  const result = await page.evaluate(() => {
    const selected = flowNode(flowSelection.id).step;
    const original = [{ if: 'check.changed', then: [selected], else: [{ end: 'normal' }] }];
    graphFromSteps(original);
    const roundtrip = graphToSteps();
    graphFromSteps(roundtrip);
    return graphToSteps();
  });
  expect(result[0].if).toBe('check.changed');
  expect(result[0].then[0]).toMatchObject({ module: 'config-deploy', with: { config_name: 'site.conf', config_version: 1, dest: '/etc/site.conf', mode: '0640', owner: 'root', group: 'www-data', validator: 'nginx', service: 'nginx' } });
  expect(result[0].else[0]).toEqual({ end: 'normal' });
  await page.evaluate(() => renderVisual());
  await page.locator('.flow-node').filter({ hasText: 'config-deploy' }).click();
  await expect(inspector.getByLabel('Pinned configuration version')).toHaveValue('1');
  await inspector.getByLabel('Pinned configuration version').fill('0');
  await page.locator('[data-editor-mode="yaml"]').click();
  await expect(page.locator('#library-feedback')).toContainText('positive pinned version');
  await expect(page.locator('[data-editor-mode="visual"]')).toHaveAttribute('aria-pressed', 'true');
  await inspector.getByLabel('Pinned configuration version').fill('1');
  await page.locator('[data-editor-mode="yaml"]').click();
  await expect.poll(() => rendered).toBeTruthy();
  expect(rendered.runbook.steps[0].then[0]).toMatchObject(result[0].then[0]);
  expect(errors).toEqual([]);
});

test('creates a new file and keeps existing library tabs usable when configs fail', async ({ page }) => {
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true' } }));
  await page.route('**/api/library/runbooks', route => route.fulfill({ json: [{ name: 'existing', version: 1, updated_at: 1700000000 }] }));
  await page.route('**/api/library/modules', route => route.fulfill({ json: [] }));
  let failing = true;
  const writes = [];
  await page.route('**/api/library/configs**', async route => {
    if (failing) return route.fulfill({ status: 503, body: 'unavailable' });
    if (route.request().method() === 'POST') {
      writes.push(route.request().postDataJSON());
      return route.fulfill({ status: 201, json: { name: 'new.conf', version: 1, content: writes[0].content } });
    }
    return route.fulfill({ json: writes.length ? [{ name: 'new.conf', version: 1, updated_at: 1700000000 }] : [] });
  });
  await page.goto('/library');
  await expect(page.locator('#runbook-list')).toContainText('existing');
  await page.setViewportSize({ width: 375, height: 812 });
  await page.getByRole('tab', { name: 'Configurations' }).click();
  await expect(page.locator('#config-feedback')).toContainText('HTTP 503');
  failing = false;
  await page.locator('#config-name').fill('new.conf');
  await page.locator('#config-filename').fill('new.conf');
  await page.locator('#config-content').fill('enabled=true\n');
  await page.locator('#config-save').click();
  await expect(page.locator('#config-list')).toContainText('new.conf');
  await expect(page.locator('#config-current-version')).toContainText('v1');
  const bounds = await page.locator('#config-form').evaluate(form => {
    const parent = form.getBoundingClientRect();
    return [...form.querySelectorAll('input, textarea, button')].every(control => {
      const rect = control.getBoundingClientRect();
      return rect.left >= parent.left - 1 && rect.right <= parent.right + 1;
    });
  });
  expect(bounds).toBe(true);
  expect(writes).toEqual([{ filename: 'new.conf', content: 'enabled=true\n' }]);
});

test('lists internal modules and imports a UTF-8 configuration file', async ({ page }) => {
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true' } }));
  await page.goto('/library');
  await page.getByRole('tab', { name: 'Modules' }).click();
  await expect(page.locator('#builtin-module-list')).toContainText('config-deploy');
  await expect(page.locator('#builtin-module-list')).toContainText('config_deploy');
  await expect(page.locator('#builtin-module-list')).toContainText('Agent primitive');
  await expect(page.locator('#builtin-module-list tr').filter({ hasText: 'fetch' })).toContainText('Not supported');
  await page.getByRole('tab', { name: 'Configurations' }).click();
  await page.locator('#config-upload').setInputFiles({name: 'example.conf', mimeType: 'text/plain', buffer: Buffer.from('server { listen 8080; }\n')});
  await expect(page.locator('#config-name')).toHaveValue('example.conf');
  await expect(page.locator('#config-filename')).toHaveValue('example.conf');
  await expect(page.locator('#config-content')).toHaveValue('server { listen 8080; }\n');
  await expect(page.locator('#config-feedback')).toContainText('Save a version');
  await page.locator('#config-upload').setInputFiles({name: 'invalid.conf', mimeType: 'text/plain', buffer: Buffer.from([255])});
  await expect(page.locator('#config-feedback')).toContainText('not valid UTF-8');
  await expect(page.locator('#config-content')).toHaveValue('server { listen 8080; }\n');
});

test('stores separate display names for identical filenames and uses the selected version filename', async ({ page }) => {
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true' } }));
  await page.goto('/library');
  await page.getByRole('tab', { name: 'Configurations' }).click();
  await page.locator('#config-upload').setInputFiles({name: 'docker-compose.yml', mimeType: 'text/plain', buffer: Buffer.from('services:\n')});
  await page.locator('#config-name').fill('NextcloudAIO-Docker');
  await expect(page.locator('#config-filename')).toHaveValue('docker-compose.yml');
  await page.locator('#config-save').click();
  await expect(page.locator('#config-list tr').filter({hasText: 'NextcloudAIO-Docker'})).toContainText('docker-compose.yml');
  await page.locator('#config-new').click();
  await page.locator('#config-upload').setInputFiles({name: 'docker-compose.yml', mimeType: 'text/plain', buffer: Buffer.from('services: {}\n')});
  await page.locator('#config-name').fill('Other-Docker');
  await page.locator('#config-save').click();
  await expect(page.locator('#config-list tr').filter({hasText: 'Other-Docker'})).toContainText('docker-compose.yml');
  await page.locator('#config-list tr').filter({hasText: 'NextcloudAIO-Docker'}).getByRole('button', {name:'Edit'}).click();
  await expect(page.locator('#config-filename')).toHaveValue('docker-compose.yml');
  await page.locator('[data-editor-mode="visual"]').click();
  await page.locator('[data-block*="config-deploy"]').click();
  const inspector = page.locator('#flow-inspector');
  await inspector.getByRole('combobox', {name:'Configuration', exact:true}).selectOption('NextcloudAIO-Docker');
  await inspector.getByLabel('Destination path').fill('/srv/nextcloud/');
  await inspector.getByLabel('Destination path').blur();
  await expect(inspector.getByLabel('Destination path')).toHaveValue('/srv/nextcloud/docker-compose.yml');
});