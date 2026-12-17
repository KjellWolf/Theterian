const { test, expect } = require('@playwright/test');

test('renders task launch modes, calendar filters and schedules', async ({ page }) => {
  const calendarRequests = [];
  const entryAt = Math.floor(Date.now() / 1000) + 3600;
  await page.route('**/api/settings/server', route => route.fulfill({ json: {
    setup_completed: 'true', language: 'en_US', timezone: 'UTC', server_address: '127.0.0.1',
    agent_timeout_minutes: 15, task_timeout_minutes: 30, cve_scan_interval_hours: 24
  } }));
  await page.route('**/api/library/runbooks', route => route.fulfill({ json: [{ name: 'patch-server', version: 2 }] }));
  await page.route('**/api/agents', route => route.fulfill({ json: [{ id: 'agent-1', display_name: 'Test agent', status: 'approved' }] }));
  await page.route('**/api/groups', route => route.fulfill({ json: [] }));
  await page.route('**/api/library/schedules', route => {
    if (new URL(route.request().url()).pathname !== '/api/library/schedules') {
      return route.fallback();
    }
    if (route.request().method() === 'GET') {
      return route.fulfill({ json: { items: [{ id: 'schedule-1', runbook_name: 'patch-server', target_name: 'Test agent', target_type: 'agent', kind: 'recurring', recurrence: 'daily', weekdays: [], enabled: true, next_run_at: entryAt, last_run_at: null }] } });
    }
    return route.fulfill({ status: 201, json: { id: 'schedule-2' } });
  });
  await page.route('**/api/library/schedules/calendar**', route => {
    calendarRequests.push(new URL(route.request().url()).searchParams);
    return route.fulfill({ json: { timezone: 'UTC', entries: [{ at: entryAt, kind: 'recurring', runbook_name: 'patch-server', target_name: 'Test agent' }] } });
  });
  await page.route('**/api/tasks', route => route.fulfill({ json: [] }));

  await page.goto('/tasks');
  await expect(page.locator('#task-runbook')).toHaveValue('patch-server');
  await expect(page.locator('#task-target')).toHaveValue('agent-1');
  await expect(page.locator('#calendar-grid .calendar-day')).toHaveCount(28);
  await expect(page.locator('#calendar-grid .calendar-entry')).toContainText('patch-server');

  await page.locator('label:has(input[value="once"])').click();
  await expect(page.locator('#task-once-fields')).toBeVisible();
  await expect(page.locator('#task-recurring-fields')).toBeHidden();
  await page.locator('label:has(input[value="recurring"])').click();
  await expect(page.locator('#task-recurring-fields')).toBeVisible();
  await expect(page.locator('#task-once-fields')).toBeHidden();

  const filteredCalendar = page.waitForResponse(response => {
    if (!response.url().includes('/api/library/schedules/calendar')) return false;
    return new URL(response.url()).searchParams.get('once') === 'false';
  });
  await page.locator('#filter-once').uncheck();
  await filteredCalendar;
  expect(calendarRequests.at(-1).get('once')).toBe('false');
  await page.locator('[data-task-tab="schedule-tab"]').click();
  await expect(page.locator('#schedule-list')).toContainText('patch-server');
  await expect(page.locator('#schedule-list')).toContainText('Test agent');
});
