const { test, expect } = require('@playwright/test');

test('renders integrations and administrator password controls', async ({ page }) => {
  await page.goto('/integrations');
  await expect(page.getByRole('heading', { name: 'Integrations' })).toBeVisible();
  await expect(page.locator('#github-form')).toBeVisible();
  await expect(page.locator('#monitoring-form')).toBeVisible();
  await page.goto('/settings');
  await expect(page.getByRole('heading', { name: 'Administrator password' })).toBeVisible();
  await expect(page.locator('#password-form')).toBeVisible();
});
