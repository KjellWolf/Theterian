const { test, expect } = require('@playwright/test');

test.beforeEach(async ({ page }) => {
  let installStatus = 'enrolled';
  const agents = Array.from({ length: 253 }, (_, index) => ({
    id: `agent-${String(index).padStart(3, '0')}`,
    display_name: `Agent ${String(index).padStart(3, '0')}`,
    hostname: `host-${String(index).padStart(3, '0')}`,
    primary_ip: `10.0.0.${index}`,
    agent_version: index % 2 ? '1.2.0' : '1.10.0',
    agent_build: `build-${index}`,
    status: index % 3 === 0 ? 'pending' : index % 3 === 1 ? 'active' : 'offline',
    outdated: index % 4 === 0,
    last_seen_at: index === 0 ? null : 1700000000 + index,
    group_ids: index % 2 ? ['group-1'] : [],
    tags: index % 2 ? ['production'] : []
  }));
  await page.route('**/api/agents**', route => route.fulfill({ json: agents }));
  await page.route('**/api/groups**', route => route.fulfill({ json: [{ id: 'group-1', name: 'Servers', description: 'Production', agent_ids: ['agent-001'] }] }));
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true', agent_public_origin: 'https://agent.example:44323', enrollment_public_origin: 'https://enroll.example:44322' } }));
  await page.route('**/_auth/csrf', route => route.fulfill({ json: { token: 'test-token' } }));
  await page.route('**/api/admin/agent-installs**', route => {
    const pathname = new URL(route.request().url()).pathname;
    if (route.request().method() === 'POST' && pathname.endsWith('/revoke')) {
      installStatus = 'revoked';
      return route.fulfill({ status: 200, json: { status: 'revoked' } });
    }
    if (route.request().method() === 'POST') {
      return route.fulfill({ status: 201, json: { id: 'install-001', install_path: '/installscript-test.sh', server_pin: 'sha256//AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', ca_sha256: 'a'.repeat(64), expires_at: 1900000000 } });
    }
    if (pathname.endsWith('/install-001')) return route.fulfill({ json: { status: installStatus } });
    return route.fulfill({ json: [{ id: 'install-001', status: installStatus, expires_at: 1900000000, download_count: 0, max_downloads: 1 }] });
  });
  await page.goto('/agents');
  await expect(page.locator('#agents tbody tr')).toHaveCount(50);
});

test('keeps an enrolled host usable and advances onboarding', async ({ page }) => {
  await expect(page.locator('[data-tab="agents-tab"]')).toHaveAttribute('aria-selected', 'true');
  await page.locator('[data-tab="enrollment-tab"]').click();
  await expect(page.locator('#enrollment-tab')).toBeVisible();
  await page.locator('#onboarding-open').click();
  await expect(page.locator('#onboarding-create')).toBeEnabled();
  await page.locator('#onboarding-create').click();
  await expect(page.locator('#onboarding-command')).toContainText('/installscript-test.sh');
  await page.locator('#onboarding-wait').click();
  await expect(page.locator('#onboarding-status')).toContainText('Host enrolled');
  await expect(page.locator('#onboarding-cancel')).toBeHidden();
  await expect(page.locator('#onboarding-next')).toBeVisible();
});

test('can enroll another host while the previous host is pending approval', async ({ page }) => {
  let createRequests = 0;
  await page.route('**/api/admin/agent-installs', async route => {
    if (route.request().method() === 'POST') {
      createRequests++;
      return route.fulfill({ status: 201, json: { id: `install-00${createRequests}`, install_path: `/installscript-test-${createRequests}.sh`, server_pin: 'sha256//AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', ca_sha256: 'a'.repeat(64), expires_at: 1900000000 } });
    }
    return route.fallback();
  });
  await page.locator('[data-tab="enrollment-tab"]').click();
  await page.locator('#onboarding-open').click();
  await page.locator('#onboarding-create').click();
  await expect(page.locator('#onboarding-command')).toContainText('/installscript-test-1.sh');
  await page.locator('#onboarding-wait').click();
  await expect(page.locator('#onboarding-status')).toContainText('Host enrolled');
  await expect(page.locator('#onboarding-status')).toContainText('approval pending');
  await page.locator('#onboarding-next').click();
  await expect(page.locator('#onboarding-create')).toBeEnabled();
  await page.locator('#onboarding-create').click();
  await expect(page.locator('#onboarding-command')).toContainText('/installscript-test-2.sh');
  expect(createRequests).toBe(2);
});

test('paginates, sorts and filters the whole agent inventory', async ({ page }) => {
  await expect(page.locator('#agents .table-pager')).toContainText('1 to 50 of 253');
  await page.locator('#agents [data-page="next"]').click();
  await expect(page.locator('#agents .table-pager')).toContainText('51 to 100 of 253');
  await page.locator('#agents [data-sort="hostname"]').click();
  await expect(page.locator('#agents tbody tr').first()).toContainText('host-000');
  await page.locator('#agents [data-sort="hostname"]').click();
  await expect(page.locator('#agents tbody tr').first()).toContainText('host-252');
  await page.reload();
  await expect(page.locator('#agents tbody tr').first()).toContainText('host-252');
  await page.locator('#agent-search').fill('host-123');
  await expect(page.locator('#agents tbody tr')).toHaveCount(1);
  await expect(page.locator('#agents tbody')).toContainText('Agent 123');
  await page.locator('#agent-search').fill('');
  await page.locator('[data-status="pending"]').click();
  await page.locator('[data-outdated]').click();
  await expect(page.locator('#agents .table-pager')).toContainText('1 to 22 of 22');
});

test('keeps missing timestamps last and exposes group and tag controls', async ({ page }) => {
  await page.locator('#agents [data-size]').selectOption('0');
  await page.locator('#agents [data-sort="seen"]').click();
  await expect(page.locator('#agents tbody tr').last()).toContainText('host-000');
  await page.locator('#agents [data-sort="seen"]').click();
  await expect(page.locator('#agents tbody tr').last()).toContainText('host-000');
  await page.locator('[data-expand-agent="agent-001"]').click();
  await expect(page.locator('#agent-group-agent-001')).toBeVisible();
  await expect(page.locator('#agent-tag-agent-001')).toBeVisible();
  await page.locator('[data-tab="groups-tab"]').click();
  await page.locator('[data-expand-group="group-1"]').click();
  await expect(page.locator('#groups .group-members')).toContainText('host-001');
  await page.locator('#group-search-group-1').fill('host-002');
  await expect(page.locator('#group-results-group-1')).toContainText('host-002');
});

test('submits group and tag assignments from agent details', async ({ page }) => {
  await page.route('**/api/agents/agent-000/groups', route => route.fulfill({ status: 204 }));
  await page.route('**/api/agents/agent-000/tags', route => route.fulfill({ status: 204 }));
  await page.locator('[data-expand-agent="agent-000"]').click();
  await page.locator('#agent-group-agent-000').fill('Servers');
  const groupRequest = page.waitForRequest(request => request.url().endsWith('/api/agents/agent-000/groups') && request.method() === 'PUT');
  await page.locator('[data-add-group="agent-000"]').click();
  expect((await groupRequest).postDataJSON()).toEqual({ group_ids: ['group-1'] });
  await expect(page.locator('#agent-tag-agent-000')).toBeVisible();
  await page.locator('#agent-tag-agent-000').fill('production');
  const tagRequest = page.waitForRequest(request => request.url().endsWith('/api/agents/agent-000/tags') && request.method() === 'PUT');
  await page.locator('[data-add-tag="agent-000"]').click();
  expect((await tagRequest).postDataJSON()).toEqual({ tags: ['production'] });
});

test('removes agents from groups in agent and group details', async ({ page }) => {
  await page.route('**/api/agents/agent-001/groups', route => route.fulfill({ status: 204 }));
  await page.locator('[data-expand-agent="agent-001"]').click();
  page.once('dialog', dialog => dialog.accept());
  const fromAgent = page.waitForRequest(request => request.url().endsWith('/api/agents/agent-001/groups') && request.method() === 'PUT');
  await page.getByRole('button', {name: 'Remove Agent 001 from Servers'}).click();
  expect((await fromAgent).postDataJSON()).toEqual({group_ids: []});

  await page.locator('[data-tab="groups-tab"]').click();
  await page.locator('[data-expand-group="group-1"]').click();
  page.once('dialog', dialog => dialog.accept());
  const fromGroup = page.waitForRequest(request => request.url().endsWith('/api/agents/agent-001/groups') && request.method() === 'PUT');
  await page.getByRole('button', {name: 'Remove host-001 from Servers'}).click();
  expect((await fromGroup).postDataJSON()).toEqual({group_ids: []});
});