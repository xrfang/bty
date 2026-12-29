// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
  getUser: vi.fn(),
  listPrefs: vi.fn(),
  listSkills: vi.fn(),
  deletePref: vi.fn(),
  deleteSkill: vi.fn(),
  getPref: vi.fn(),
  getSkill: vi.fn(),
  exportPrefs: vi.fn(),
  exportSkills: vi.fn(),
}));

vi.mock('@/lib/api', () => mocks);

import { SkillTab } from './skill-tab';

let container: HTMLDivElement;
let root: ReturnType<typeof createRoot>;

beforeEach(() => {
  (globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
  mocks.getUser.mockResolvedValue({ data: { user: { id: 1, admin: '1' } } });
  mocks.listPrefs.mockResolvedValue([
    { name: 'pref-one', title: 'First pref', usage: 0, rank: 1 },
    { name: 'pref-two', title: 'Second pref', usage: 0, rank: 2 },
  ]);
  mocks.listSkills.mockResolvedValue([]);
  mocks.deletePref.mockResolvedValue(undefined);
  mocks.deleteSkill.mockResolvedValue(undefined);
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.clearAllMocks();
});

async function settle() {
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
}

function clickEl(el: HTMLElement) {
  act(() => {
    el.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    el.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }));
    el.click();
  });
}

function clickText(text: string) {
  const el = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes(text));
  expect(el, `button containing ${text}`).toBeTruthy();
  clickEl(el!);
}

describe('SkillTab batch delete', () => {
  it('opens confirm and calls deletePref for checked pref', async () => {
    act(() => root.render(createElement(SkillTab)));
    await settle();
    await settle();

    const checkbox = container.querySelector(
      'input[aria-label="选择 pref-two"]',
    ) as HTMLInputElement;
    expect(checkbox).toBeTruthy();
    clickEl(checkbox);
    await settle();

    expect(container.textContent).toContain('已选');

    // 导出右侧的分裂按钮下拉
    const more = container.querySelector('button[aria-label="更多操作"]') as HTMLButtonElement;
    expect(more).toBeTruthy();
    clickEl(more);
    await settle();

    clickText('删除');
    await settle();

    expect(container.textContent).toContain('将删除 1 项偏好');

    // 确认弹窗里的删除按钮（最后一个文本为“删除”的按钮）
    const buttons = [...container.querySelectorAll('button')].filter(
      (b) => b.textContent?.trim() === '删除',
    );
    const confirm = buttons[buttons.length - 1];
    expect(confirm).toBeTruthy();
    clickEl(confirm!);
    await settle();
    await settle();

    expect(mocks.deletePref).toHaveBeenCalledWith('pref-two', 1);
  });
});

describe('SkillTab batch delete error', () => {
  it('shows API error inside the confirm modal instead of silently doing nothing', async () => {
    mocks.deletePref.mockRejectedValueOnce({ mesg: '删除失败测试' });
    act(() => root.render(createElement(SkillTab)));
    await settle();
    await settle();

    const checkbox = container.querySelector(
      'input[aria-label="选择 pref-one"]',
    ) as HTMLInputElement;
    clickEl(checkbox);
    await settle();

    const more = container.querySelector('button[aria-label="更多操作"]') as HTMLButtonElement;
    clickEl(more);
    await settle();
    clickText('删除');
    await settle();

    const buttons = [...container.querySelectorAll('button')].filter(
      (b) => b.textContent?.trim() === '删除',
    );
    const confirm = buttons[buttons.length - 1];
    clickEl(confirm!);
    await settle();
    await settle();

    expect(container.textContent).toContain('删除失败测试');
    expect(container.textContent).toContain('将删除 1 项偏好');
  });
});

describe('SkillTab dropdown mouse sequence', () => {
  it('keeps the delete menu item mounted through mousedown so click can fire', async () => {
    act(() => root.render(createElement(SkillTab)));
    await settle();
    await settle();

    const checkbox = container.querySelector(
      'input[aria-label="选择 pref-one"]',
    ) as HTMLInputElement;
    clickEl(checkbox);
    await settle();

    const more = container.querySelector('button[aria-label="更多操作"]') as HTMLButtonElement;
    clickEl(more);
    await settle();

    const deleteItem = [...container.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('删除'),
    );
    expect(deleteItem).toBeTruthy();

    act(() => {
      deleteItem!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    });
    expect(document.body.contains(deleteItem!)).toBe(true);

    clickEl(deleteItem!);
    await settle();
    expect(container.textContent).toContain('将删除 1 项偏好');
  });
});
