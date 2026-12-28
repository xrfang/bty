import { afterEach, describe, expect, it, vi } from 'vitest';
import { setPathWritable } from './paths';

describe('setPathWritable', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('POST 到写权限接口并透传 id/writable，返回后端条目', async () => {
    const data = {
      id: 7,
      path: '/tmp/x',
      writable: false,
      effective_writable: true,
      locked: false,
    };
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ code: 200, data }),
    });
    vi.stubGlobal('fetch', fetchMock);

    const got = await setPathWritable('sid-1', 7, false);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('/api/paths/sid-1/writable');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body)).toEqual({ id: 7, writable: false });
    expect(got).toEqual(data);
  });

  it('后端拒绝时抛出带 mesg 的错误', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        json: async () => ({ code: 400, mesg: '项目目录必须可写' }),
      }),
    );
    await expect(setPathWritable('sid-1', 3, false)).rejects.toMatchObject({
      code: 400,
      mesg: '项目目录必须可写',
    });
  });
});
