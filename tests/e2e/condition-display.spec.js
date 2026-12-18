const { test, expect } = require('@playwright/test');

test('describes conditions with two branch ports', async ({ page }) => {
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true' } }));
  await page.goto('/library');
  const result = await page.evaluate(() => {
    const node = { id: 'condition-1', kind: 'condition', step: { if: 'reboot_check.changed' }, x: 0, y: 0 };
    const container = document.createElement('div');
    container.innerHTML = flowNodeHTML(node);
    const description = container.querySelector('.flow-node-meta');
    return {
      text: description.textContent,
      expression: description.title,
      rows: Array.from(container.querySelectorAll('.flow-row'), row => ({ text: row.textContent, port: row.querySelector('.flow-port').dataset.port, hint: row.title })),
      complex: conditionDescription('result.count > 2'),
      empty: conditionDescription('')
    };
  });
  expect(result.text).toBe('If reboot_check reported a change');
  expect(result.expression).toBe('reboot_check.changed');
  expect(result.rows.map(row => [row.text, row.port])).toEqual([['Then', 'then'], ['Else', 'else']]);
  expect(result.rows.every(row => row.hint)).toBe(true);
  expect(result.complex).toBe('If result.count > 2 is true');
  expect(result.empty).toBeTruthy();
});

test('describes reboot requirements without exposing register syntax', async ({ page }) => {
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true' } }));
  await page.goto('/library');
  const result = await page.evaluate(() => {
    flow = emptyFlow();
    const check = addFlowNode('module', {module: 'reboot-required', name: 'Reboot requirement', register: 'reboot_check'}, 0, 0);
    const condition = addFlowNode('condition', {if: 'reboot_check.changed'}, 260, 0);
    flow.edges.push({from: check.id, to: condition.id, port: 'out'});
    flowSelection = {type: 'node', id: condition.id};
    const container = document.createElement('div');
    container.innerHTML = flowNodeHTML(condition);
    const fields = conditionFields(condition.step);
    return {
      title: container.querySelector('.flow-node-head').textContent,
      description: container.querySelector('.flow-node-meta').textContent,
      rows: Array.from(container.querySelectorAll('.flow-row'), row => row.textContent),
      inspectorText: fields.textContent,
      inspectorDisabled: fields.querySelector('select').disabled,
      technicalExpressionVisible: fields.textContent.includes('reboot_check.changed')
    };
  });
  expect(result.title).toBe('Is a reboot required?');
  expect(result.description).toBe('Result of the reboot check');
  expect(result.rows).toEqual(['Reboot required', 'No reboot']);
  expect(result.inspectorText).toContain('A reboot is required');
  expect(result.inspectorDisabled).toBe(true);
  expect(result.technicalExpressionVisible).toBe(false);
});

test('preserves shared continuations and explicit ends when converting existing flows', async ({ page }) => {
  await page.route('**/api/settings/server', route => route.fulfill({ json: { setup_completed: 'true' } }));
  await page.goto('/library');
  const result = await page.evaluate(() => {
    const original = [
      { if: 'first', then: [{ module: 'first-yes' }], else: [{ if: 'second', then: [{ end: 'success' }], else: [{ module: 'second-no' }] }] },
      { module: 'shared' },
      { end: 'normal' }
    ];
    graphFromSteps(original);
    const converted = graphToSteps();
    function run(steps, choices, output = []) {
      for (const step of steps) {
        if (step.end) { output.push(`end:${step.end}`); return true; }
        if (step.if) {
          if (run(choices[step.if] ? step.then : step.else, choices, output)) return true;
        } else output.push(step.module);
      }
      return false;
    }
    const scenarios = [{first: true, second: false}, {first: false, second: true}, {first: false, second: false}];
    const traces = scenarios.map(choices => {
      const before = [], after = [];
      run(original, choices, before);
      run(converted, choices, after);
      return {before, after};
    });
    let unreachableError = '';
    try { graphFromSteps([{end: 'normal'}, {module: 'unreachable'}]); } catch (error) { unreachableError = error.message; }
    return {traces, conditionHasOut: flow.nodes.some(node => node.kind === 'condition' && flowOutgoing(node.id, 'out')), unreachableError};
  });
  for (const trace of result.traces) expect(trace.after).toEqual(trace.before);
  expect(result.conditionHasOut).toBe(false);
  expect(result.unreachableError).toContain('YAML');
});